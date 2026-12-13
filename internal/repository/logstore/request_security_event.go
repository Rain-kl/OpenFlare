// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"fmt"
	"math"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm"
)

var errEvidenceMismatch = errors.New("inconsistent request security events")

// A switch must stop before clearing the destination if child-first writes
// were interrupted, identities collide, or a request lacks evidence. Include
// ordinal zero for the parent so an absent parent or repeated ordinal fails.
const inconsistentRequestEvents = `SELECT count(*) FROM (
    SELECT access_log_id,request_id,node_id,logged_at FROM (
        SELECT id AS access_log_id,request_id,node_id,logged_at,detection_count AS expected,0 AS pos
        FROM of_node_access_logs WHERE detection_count <> 0
        UNION ALL
        SELECT access_log_id,request_id,node_id,logged_at,0 AS expected,ordinal AS pos
        FROM of_request_security_events
    ) AS facts
    GROUP BY access_log_id,request_id,node_id,logged_at
    HAVING max(expected) = 0 OR count(*) <> max(expected)+1
        OR max(pos) <> max(expected) OR count(DISTINCT pos) <> max(expected)+1
    LIMIT 1
) AS invalid`
const duplicateEventIDs = `SELECT count(*) FROM (
    SELECT event_id FROM of_request_security_events GROUP BY event_id HAVING count(*) > 1 LIMIT 1
) AS invalid`

func validateEventExport(countInvalid func(string) (int64, error)) error {
	for _, q := range []string{inconsistentRequestEvents, duplicateEventIDs} {
		n, err := countInvalid(q)
		if err != nil {
			return err
		}
		if n != 0 {
			return errEvidenceMismatch
		}
	}
	return nil
}

// ClickHouse must reject invalid evidence before reserving a receipt, but
// only the actual writer or reconciliation needs the flattened event rows.
func validatedEventCount(rows []m.NodeAccessLog) (int, error) {
	total := 0
	for i := range rows {
		r := &rows[i]
		n := len(r.SecurityEvents)
		if n != int(r.DetectionCount) || n > m.MaxRequestEvents {
			return 0, errEvidenceMismatch
		}
		if n > 0 && (r.ID == 0 || r.ID > math.MaxInt64 || r.RequestID == "" || r.NodeID == "") {
			return 0, errEvidenceMismatch
		}
		total += n
	}
	return total, nil
}

func bindRequestEvents(rows []m.NodeAccessLog) ([]m.RequestSecurityEvent, error) {
	total, err := validatedEventCount(rows)
	if err != nil || total == 0 {
		return nil, err
	}
	events := make([]m.RequestSecurityEvent, 0, total)
	for i := range rows {
		r := &rows[i]
		if r.DetectionCount == 0 {
			continue
		}
		// Bind copies only: the receipt hashes the original request projection.
		loggedAt := logTimestamp(r.LoggedAt)
		for j, e := range r.SecurityEvents {
			e.AccessLogID, e.RequestID, e.NodeID = r.ID, r.RequestID, r.NodeID
			e.LoggedAt = loggedAt
			e.Ordinal = int16(j + 1)
			events = append(events, e)
		}
	}
	return events, nil
}

type requestEventsReader interface {
	readRequestEvents(ctx context.Context, ids []uint64, limit int) ([]m.RequestSecurityEvent, error)
}

// One ordered read per page, not one query per request. Only requested for
// exact detail and frozen copies. A partial read must never be re-exported.
func hydrateRequestEvents(ctx context.Context, store requestEventsReader, rows []m.NodeAccessLog) error {
	var total int
	var ids []uint64
	var parents map[uint64]*m.NodeAccessLog
	for i := range rows {
		r := &rows[i]
		if r.DetectionCount == 0 {
			continue
		}
		if parents == nil {
			parents = make(map[uint64]*m.NodeAccessLog)
		}
		if r.DetectionCount < 0 || r.DetectionCount > m.MaxRequestEvents || parents[r.ID] != nil {
			return errEvidenceMismatch
		}
		parents[r.ID] = r
		ids = append(ids, r.ID)
		total += int(r.DetectionCount)
	}
	if total == 0 {
		return nil
	}
	events, err := store.readRequestEvents(ctx, ids, total+1)
	if err != nil {
		return err
	}
	if len(events) != total {
		return errEvidenceMismatch
	}
	for i := range events {
		e := &events[i]
		r := parents[e.AccessLogID]
		if r == nil || r.RequestID != e.RequestID || r.NodeID != e.NodeID || !e.LoggedAt.Equal(r.LoggedAt) ||
			int(e.Ordinal) != len(r.SecurityEvents)+1 || e.Ordinal > r.DetectionCount {
			return errEvidenceMismatch
		}
		e.LoggedAt = e.LoggedAt.UTC()
		r.SecurityEvents = append(r.SecurityEvents, *e)
	}
	return nil
}

func writeRequestFacts(tx *gorm.DB, rows []m.NodeAccessLog) error {
	events, err := bindRequestEvents(rows)
	if err != nil {
		return err
	}
	if err = tx.CreateInBatches(rows, insertBatchSize).Error; err != nil || len(events) == 0 {
		return err
	}
	return tx.CreateInBatches(events, insertBatchSize).Error
}

func (s *gormLogStore) readRequestEvents(ctx context.Context, ids []uint64, limit int) ([]m.RequestSecurityEvent, error) {
	var events []m.RequestSecurityEvent
	err := s.db.WithContext(ctx).Where("access_log_id IN ?", ids).
		Order("access_log_id, ordinal").Limit(limit).Find(&events).Error
	return events, err
}

const eventRequestSQL = "SELECT request_id FROM of_request_security_events WHERE event_id = ? LIMIT 2"

func (s *gormLogStore) RequestIDByEvent(ctx context.Context, eventID string) (string, error) {
	var ids []string
	if err := s.db.WithContext(ctx).Raw(eventRequestSQL, eventID).Scan(&ids).Error; err != nil {
		return "", err
	}
	return eventRequestID(ids)
}

func eventRequestID(ids []string) (string, error) {
	switch len(ids) {
	case 0:
		return "", nil
	case 1:
		return ids[0], nil
	default:
		return "", fmt.Errorf("%w: ambiguous event ID", errEvidenceMismatch)
	}
}

// Keep relational expiry and explicit deletion atomic. Return the request
// count, not a sum that would inflate traffic by the number of detections.
func (s *gormLogStore) deleteRequestFacts(ctx context.Context, condition string, args ...any) (int64, error) {
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	var affected int64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Where(condition, args...).Delete(&m.NodeAccessLog{})
		if result.Error != nil {
			return result.Error
		}
		affected = result.RowsAffected
		if err := tx.Where(condition, args...).Delete(&m.RequestSecurityEvent{}).Error; err != nil {
			return err
		}
		if err := tx.Where(condition, args...).Delete(&m.RequestDetail{}).Error; err != nil {
			return err
		}
		return tx.Where(condition, args...).Delete(&m.TemporalEvidence{}).Error
	})
	return affected, err
}
