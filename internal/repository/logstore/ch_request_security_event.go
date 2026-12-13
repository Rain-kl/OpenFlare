// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseLogStore) insertRequestEvents(ctx context.Context, events []m.RequestSecurityEvent) error {
	return chBatchInsert(ctx, s, m.RequestSecurityEvent{}.BatchInsertSQL(), len(events), func(batch driver.Batch, _ time.Time) error {
		for _, e := range events {
			if err := batch.Append(e.EventID, e.AccessLogID, e.RequestID, e.NodeID, e.LoggedAt, e.Ordinal, e.FlowID, e.FlowNodeID,
				e.Reason, e.AttackGroupID, e.RuleID, e.RuleLevel, e.EffectiveAttackRule); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *clickhouseLogStore) readRequestEvents(ctx context.Context, ids []uint64, limit int) ([]m.RequestSecurityEvent, error) {
	return readCHRequestEvents(ctx, ids, nil, limit)
}

func readCHRequestEvents(ctx context.Context, ids []uint64, eventIDs []string, limit int) ([]m.RequestSecurityEvent, error) {
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	condition := "access_log_id IN (?)"
	args := []any{ids}
	if len(eventIDs) > 0 {
		// Reconciliation must also see a colliding ID on another parent.
		condition += " OR event_id IN (?)"
		args = append(args, eventIDs)
	}
	rows, err := conn.Query(ctx, "SELECT "+m.RequestSecurityEvent{}.InsertColumns()+
		" FROM of_request_security_events WHERE "+condition+" ORDER BY access_log_id, ordinal LIMIT ?"+chExactReadSettings, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []m.RequestSecurityEvent
	for rows.Next() {
		var e m.RequestSecurityEvent
		if err := rows.Scan(&e.EventID, &e.AccessLogID, &e.RequestID, &e.NodeID, &e.LoggedAt, &e.Ordinal, &e.FlowID, &e.FlowNodeID,
			&e.Reason, &e.AttackGroupID, &e.RuleID, &e.RuleLevel, &e.EffectiveAttackRule); err != nil {
			return nil, err
		}
		result = append(result, e)
	}
	return result, rows.Err()
}

func (s *clickhouseLogStore) RequestIDByEvent(ctx context.Context, eventID string) (string, error) {
	conn, err := chConn()
	if err != nil {
		return "", err
	}
	rows, err := conn.Query(ctx, eventRequestSQL+chExactReadSettings, eventID)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return eventRequestID(ids)
}
