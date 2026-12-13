// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// ErrAssessmentPageFull requests a smaller address prefix before fetching child events.
var ErrAssessmentPageFull = errors.New("too many requests for one assessment page")

// Bound the working set independently of the number of retained requests.
// Re-read the selected sources, including earlier hits that a late row may join.
const (
	AssessmentRequestLimit = 8192
	assessmentWindow       = " FROM of_node_access_logs WHERE id > ? AND remote_addr <> '' AND logged_at >= "
	assessmentSources      = "SELECT DISTINCT remote_addr" + assessmentWindow
	assessmentSourceOrder  = " AND remote_addr > ? ORDER BY remote_addr LIMIT 128"
	assessmentSourcePage   = " AND id <= ?" + assessmentSourceOrder
	assessmentColumns      = "id, node_id, logged_at, remote_addr, host, substr(path, 1, 256) AS path, status_code, waf_action, request_id, started_at_unix_us, client_ip_source, site_route_id, site_release_sequence, site_payload_checksum, detection_count, detections_truncated"
	assessmentHistory      = " FROM of_node_access_logs WHERE remote_addr IN ? AND id <= ? AND logged_at >= "
	assessmentQuery        = "SELECT " + assessmentColumns + assessmentHistory
	assessmentCounts       = "SELECT remote_addr, COUNT(*)" + assessmentHistory
	assessmentRequestPage  = " ORDER BY logged_at DESC, id DESC LIMIT "
	intelligenceTables     = " IN ('of_node_access_logs','of_request_security_events','of_temporal_evidence','of_request_details') ORDER BY 1"
)

func (s *gormLogStore) AssessmentWindow(ctx context.Context, after uint64, since time.Time) (uint64, int64, error) {
	var high uint64
	var n int64
	err := s.db.WithContext(ctx).Raw("SELECT COALESCE(MAX(id),0), COUNT(DISTINCT remote_addr)"+assessmentWindow+"?", after, since).Row().Scan(&high, &n)
	return high, n, err
}

func (s *clickhouseLogStore) AssessmentWindow(ctx context.Context, after uint64, since time.Time) (uint64, int64, error) {
	c, err := chConn()
	if err != nil {
		return 0, 0, err
	}
	var high, n uint64
	const query = "SELECT max(id), uniqExact(remote_addr)" + assessmentWindow + chLogTimeParam + chExactReadSettings
	err = c.QueryRow(ctx, query, after, chLogTimeBoundary(since)).Scan(&high, &n)
	return high, safeInt64Count(n), err
}

func (s *gormLogStore) AssessmentSources(ctx context.Context, after, high uint64, last string, since time.Time) ([]string, error) {
	var out []string
	query := assessmentSources + "?" + assessmentSourcePage
	// A full replay covers almost all IDs. Keep SQLite on the ordered source
	// index instead of sorting the whole ID range for each page after ANALYZE.
	if after == 0 && !isPostgresDialect(s.db) {
		query = assessmentSources + "? AND likely(id <= ?)" + assessmentSourceOrder
	}
	err := s.db.WithContext(ctx).Raw(query, after, since, high, last).Scan(&out).Error
	return out, err
}

func (s *clickhouseLogStore) AssessmentSources(ctx context.Context, after, high uint64, last string, since time.Time) ([]string, error) {
	return chStringColumn(ctx, assessmentSources+chLogTimeParam+assessmentSourcePage, after, chLogTimeBoundary(since), high, last)
}

func (s *gormLogStore) IntelligenceTables(ctx context.Context) ([]string, error) {
	q := "SELECT name FROM sqlite_master WHERE type='table' AND name"
	if isPostgresDialect(s.db) {
		q = "SELECT table_name FROM information_schema.tables WHERE table_schema=current_schema() AND table_name"
	}
	var out []string
	err := s.db.WithContext(ctx).Raw(q + intelligenceTables).Scan(&out).Error
	return out, err
}

func (s *clickhouseLogStore) IntelligenceTables(ctx context.Context) ([]string, error) {
	return chStringColumn(ctx, "SELECT name FROM system.tables WHERE database=currentDatabase() AND name"+intelligenceTables)
}

func chStringColumn(ctx context.Context, query string, args ...any) ([]string, error) {
	c, err := chConn()
	if err != nil {
		return nil, err
	}
	rows, err := c.Query(ctx, query+chExactReadSettings, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err = rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *gormLogStore) AssessmentRequestCounts(ctx context.Context, ips []string, high uint64, since time.Time) (map[string]uint64, error) {
	rows, err := s.db.WithContext(ctx).Raw(assessmentCounts+"? GROUP BY remote_addr", ips, high, since).Rows()
	if err != nil {
		return nil, err
	}
	return scanAssessmentCounts(rows)
}

func (s *clickhouseLogStore) AssessmentRequestCounts(ctx context.Context, ips []string, high uint64, since time.Time) (map[string]uint64, error) {
	c, err := chConn()
	if err != nil {
		return nil, err
	}
	const query = assessmentCounts + chLogTimeParam + " GROUP BY remote_addr" + chExactReadSettings
	rows, err := c.Query(ctx, query, ips, high, chLogTimeBoundary(since))
	if err != nil {
		return nil, err
	}
	return scanAssessmentCounts(rows)
}

func scanAssessmentCounts(rows logRows) (map[string]uint64, error) {
	defer func() { _ = rows.Close() }()
	counts := make(map[string]uint64)
	var ip string
	var n uint64
	for rows.Next() {
		if err := rows.Scan(&ip, &n); err != nil {
			return nil, err
		}
		counts[ip] = n
	}
	return counts, rows.Err()
}

// Both drivers return assessmentColumns in the same order. Scan into one
// projection per page; append copies the values before the next row.
func scanAssessmentRequests(rows logRows, single bool) ([]m.NodeAccessLog, bool, error) {
	defer func() { _ = rows.Close() }()
	var out []m.NodeAccessLog
	var r m.NodeAccessLog
	dest := []any{
		&r.ID, &r.NodeID, &r.LoggedAt, &r.RemoteAddr, &r.Host, &r.Path, &r.StatusCode, &r.WAFAction,
		&r.RequestID, &r.StartedAtUnixUs, &r.ClientIPSource, &r.SiteRouteID, &r.SiteReleaseSequence,
		&r.SitePayloadChecksum, &r.DetectionCount, &r.DetectionsTruncated,
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, false, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > AssessmentRequestLimit {
		if !single {
			return nil, false, ErrAssessmentPageFull
		}
		return out[:AssessmentRequestLimit], true, nil
	}
	return out, false, nil
}

func (s *gormLogStore) AssessmentRequests(ctx context.Context, ips []string, high uint64, since time.Time, single bool) ([]m.NodeAccessLog, bool, error) {
	// Expose the fixed lookahead to PostgreSQL's generic plan. An unknown
	// LIMIT can favor scanning in time order over looking up sparse sources.
	query := assessmentQuery + "?" + assessmentRequestPage + strconv.Itoa(AssessmentRequestLimit+1)
	rows, err := s.db.WithContext(ctx).Raw(query, ips, high, since).Rows()
	if err != nil {
		return nil, false, err
	}
	out, truncated, err := scanAssessmentRequests(rows, single)
	if err != nil {
		return nil, false, err
	}
	for i := range out {
		normalizeAccessLogTime(&out[i])
	}
	return out, truncated, hydrateRequestEvents(ctx, s, out)
}

func (s *clickhouseLogStore) AssessmentRequests(ctx context.Context, ips []string, high uint64, since time.Time, single bool) ([]m.NodeAccessLog, bool, error) {
	c, err := chConn()
	if err != nil {
		return nil, false, err
	}
	const query = assessmentQuery + chLogTimeParam + assessmentRequestPage + "?" + chExactReadSettings
	rows, err := c.Query(ctx, query, ips, high, chLogTimeBoundary(since), AssessmentRequestLimit+1)
	if err != nil {
		return nil, false, err
	}
	out, truncated, err := scanAssessmentRequests(rows, single)
	if err != nil {
		return nil, false, err
	}
	// An external insert may be visible before its controller receipt commits.
	// Retry this page if it includes any unresolved delivery.
	var manifests []string
	if err = db.DB(db.WithPrimaryReads(ctx)).Model(&accessReceipt{}).Where("pending_ids IS NOT NULL").Pluck("pending_ids", &manifests).Error; err != nil {
		return nil, false, err
	}
	if len(manifests) > 0 {
		pending := make(map[uint64]bool)
		for _, data := range manifests {
			var reservation accessReservation
			if err = json.Unmarshal([]byte(data), &reservation); err != nil {
				return nil, false, err
			}
			for _, id := range reservation.IDs {
				pending[id] = true
			}
		}
		for i := range out {
			if pending[out[i].ID] {
				return nil, false, ErrRequestCommitUnknown
			}
		}
	}
	return out, truncated, hydrateRequestEvents(ctx, s, out)
}
