// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm/clause"
)

// Both immutable input baselines and current reports use exactly the same fact
// domain. A separate key role keeps opaque historical evidence after revision.
func (s *gormLogStore) ListLegacyCapacityFacts(ctx context.Context, since int64, after *m.CapacityHourKey, limit int) ([]m.CapacityHour, error) {
	return s.capacityFacts(ctx, since, after, limit, true)
}
func (s *gormLogStore) ListCapacityFacts(ctx context.Context, since int64, after *m.CapacityHourKey, limit int) ([]m.CapacityHour, error) {
	return s.capacityFacts(ctx, since, after, limit, false)
}
func (s *gormLogStore) capacityFacts(ctx context.Context, since int64, after *m.CapacityHourKey, limit int, baseline bool) ([]m.CapacityHour, error) {
	q := s.db.WithContext(ctx).Model(&m.CapacityHour{}).Where("baseline=? AND hour >= ? AND hour >= "+capacityFloorSQL, baseline, since)
	if after != nil {
		q = q.Where("(node_id,hour)>(?,?)", after.NodeID, after.Hour)
	}
	var rows []m.CapacityHour
	if e := q.Order("node_id,hour").Limit(limitOr(limit, migrationPageSize)).Find(&rows).Error; e != nil {
		return nil, e
	}
	return rows, nil
}

// A revision belongs to an immutable absolute publication, never to an additive
// patch. The publisher must serialize conflicting publications for one key.
func (s *gormLogStore) PutCapacityFacts(ctx context.Context, rows []m.CapacityHour) error {
	return s.putCapacityFacts(ctx, rows, false)
}
func (s *gormLogStore) putCapacityFacts(ctx context.Context, rows []m.CapacityHour, baseline bool) error {
	if len(rows) == 0 {
		return nil
	}
	if err := s.ensureWritable(ctx); err != nil {
		return err
	}
	if err := checkCapacityBatch(rows); err != nil {
		return err
	}
	cols := strings.Split(m.CapacityHour{}.InsertColumns(), ", ")
	conflict := clause.OnConflict{Columns: []clause.Column{{Name: "node_id"}, {Name: "hour"}, {Name: "baseline"}}, DoUpdates: clause.AssignmentColumns(cols[2:]), Where: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "excluded.revision > of_node_capacity_hours.revision"}}}}
	type storageRow struct {
		m.CapacityHour `gorm:"embedded"`
		Baseline       bool
	}
	data := make([]storageRow, len(rows))
	for i, f := range rows {
		data[i] = storageRow{f, baseline}
	}
	if baseline {
		conflict = clause.OnConflict{DoNothing: true}
	} // immutable; frozen readback verifies the payload
	return s.db.WithContext(ctx).Table(m.CapacityHour{}.TableName()).Clauses(conflict).CreateInBatches(data, insertBatchSize).Error
}

func (s *clickhouseLogStore) PutCapacityFacts(ctx context.Context, rows []m.CapacityHour) error {
	return s.putCapacityFacts(ctx, rows, false)
}
func (s *clickhouseLogStore) putCapacityFacts(ctx context.Context, rows []m.CapacityHour, baseline bool) error {
	if err := checkCapacityBatch(rows); err != nil {
		return err
	}
	example := m.CapacityHour{}
	return chBatchInsert(ctx, s, "INSERT INTO "+example.TableName()+" ("+example.InsertColumns()+", baseline)", len(rows), func(batch driver.Batch, _ time.Time) error {
		for _, r := range rows {
			if err := batch.Append(r.NodeID, r.Hour, r.SourceAlgorithm, r.Revision, r.CPUUsageSum, r.CPUUsageCount, r.MemoryUsageSum, r.MemoryUsageCount, r.NetworkRxBytes, r.NetworkTxBytes, r.DiskReadBytes, r.DiskWriteBytes, r.NetworkRxMin, r.NetworkRxMax, r.NetworkTxMin, r.NetworkTxMax, r.DiskReadMin, r.DiskReadMax, r.DiskWriteMin, r.DiskWriteMax, baseline); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *clickhouseLogStore) ListCapacityFacts(ctx context.Context, since int64, after *m.CapacityHourKey, limit int) ([]m.CapacityHour, error) {
	return s.capacityFacts(ctx, since, after, limit, false)
}
func (s *clickhouseLogStore) ListLegacyCapacityFacts(ctx context.Context, since int64, after *m.CapacityHourKey, limit int) ([]m.CapacityHour, error) {
	return s.capacityFacts(ctx, since, after, limit, true)
}
func (s *clickhouseLogStore) capacityFacts(ctx context.Context, since int64, after *m.CapacityHourKey, limit int, baseline bool) ([]m.CapacityHour, error) {
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	r := m.CapacityHour{}
	query := "SELECT " + r.InsertColumns() + " FROM " + r.TableName() + " FINAL WHERE baseline=? AND hour>=? AND hour>=" + capacityFloorSQL
	args := []any{baseline, since}
	if after != nil {
		query += " AND (node_id,hour)>(?,?)"
		args = append(args, after.NodeID, after.Hour)
	}
	args = append(args, limitOr(limit, migrationPageSize))
	rows, err := conn.Query(ctx, query+" ORDER BY node_id,hour LIMIT ?"+capacityExactReadSettings, args...)
	if err != nil {
		return nil, fmt.Errorf("capacity page: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]m.CapacityHour, 0)
	for rows.Next() {
		var r m.CapacityHour
		err = rows.Scan(&r.NodeID, &r.Hour, &r.SourceAlgorithm, &r.Revision, &r.CPUUsageSum, &r.CPUUsageCount, &r.MemoryUsageSum, &r.MemoryUsageCount, &r.NetworkRxBytes, &r.NetworkTxBytes, &r.DiskReadBytes, &r.DiskWriteBytes, &r.NetworkRxMin, &r.NetworkRxMax, &r.NetworkTxMin, &r.NetworkTxMax, &r.DiskReadMin, &r.DiskReadMax, &r.DiskWriteMin, &r.DiskWriteMax)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func checkCapacityBatch(rows []m.CapacityHour) error {
	seen := make(map[m.CapacityHourKey]struct{}, len(rows))
	for _, r := range rows {
		if err := r.Validate(); err != nil {
			return err
		}
		key := r.Key()
		if _, ok := seen[key]; ok {
			return fmt.Errorf("capacity publication contains a duplicate bucket: hour %d", r.Hour)
		}
		seen[key] = struct{}{}
	}
	return nil
}
