// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseLogStore) BatchInsertTemporal(ctx context.Context, rows []m.TemporalEvidence) error {
	if err := validateTemporal(rows); err != nil {
		return err
	}
	// The worker has already batched these rows. Waiting in ClickHouse's
	// async queue can exhaust its 75 ms budget before the write is confirmed.
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"async_insert": 0}))
	return chBatchInsert(ctx, s, m.TemporalEvidence{}.BatchInsertSQL(), len(rows), func(batch driver.Batch, _ time.Time) error {
		for _, r := range rows {
			if err := batch.Append(r.EvidenceID, r.LoggedAt, r.StartedAtUnixUs, r.AvailableAtUnixUs, r.SiteRouteID, r.Host, r.RemoteAddr, r.NodeID, r.Scenario, r.ScenarioVersion, r.EventCount, r.RequestIDs); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *clickhouseLogStore) TemporalRange(ctx context.Context) (time.Time, time.Time, error) {
	return chMigrationRange(ctx, m.TemporalEvidence{}.TableName(), "logged_at")
}

func (s *clickhouseLogStore) TemporalEvidence(ctx context.Context, q m.TemporalQuery) ([]m.TemporalEvidence, error) {
	sql, args, err := temporalStatement(q, true)
	if err != nil {
		return nil, err
	}
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	rows, err := conn.Query(ctx, sql+chExactReadSettings, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var data []m.TemporalEvidence
	for rows.Next() {
		var r m.TemporalEvidence
		if err := rows.Scan(&r.EvidenceID, &r.LoggedAt, &r.StartedAtUnixUs, &r.AvailableAtUnixUs, &r.SiteRouteID, &r.Host, &r.RemoteAddr, &r.NodeID, &r.Scenario, &r.ScenarioVersion, &r.EventCount, &r.RequestIDs); err != nil {
			return nil, err
		}
		data = append(data, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return data, validateTemporal(data)
}
