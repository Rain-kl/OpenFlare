// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"time"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseLogStore) DeleteAllMetricSnapshots(ctx context.Context) (int64, error) {
	return s.chTruncateTable(ctx, analyticsmodel.NodeMetricSnapshot{}.TableName())
}

func (s *clickhouseLogStore) DeleteMetricSnapshotsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.chDeleteMatching(ctx, analyticsmodel.NodeMetricSnapshot{}.TableName(), "captured_at < ?", cutoff.UTC())
}

func (s *clickhouseLogStore) DeleteAllPingRecords(ctx context.Context) (int64, error) {
	return s.chTruncateTable(ctx, analyticsmodel.NodePingRecord{}.TableName())
}

func (s *clickhouseLogStore) DeletePingRecordsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.chDeleteMatching(ctx, analyticsmodel.NodePingRecord{}.TableName(), "recorded_at < ?", cutoff.UTC())
}

func (s *clickhouseLogStore) DeletePingRecordsByTaskIDs(ctx context.Context, taskIDs []uint) (int64, error) {
	if len(taskIDs) == 0 {
		return 0, nil
	}
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	conn, err := chConn()
	if err != nil {
		return 0, err
	}
	ids := make([]uint64, len(taskIDs))
	for i, id := range taskIDs {
		ids[i] = uint64(id)
	}
	tableName := analyticsmodel.NodePingRecord{}.TableName()
	count, err := countClickHouseRows(ctx, conn, fmt.Sprintf("SELECT count() FROM %s WHERE task_id IN ?", tableName), []any{ids})
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, nil
	}
	if err := conn.Exec(ctx, fmt.Sprintf("ALTER TABLE %s DELETE WHERE task_id IN ?", tableName), ids); err != nil {
		return 0, fmt.Errorf("delete ping records by task ids: %w", err)
	}
	return count, nil
}

func (s *clickhouseLogStore) DeleteAllNetworkQualitySamples(ctx context.Context) (int64, error) {
	return s.chTruncateTable(ctx, analyticsmodel.NetworkQualitySample{}.TableName())
}

func (s *clickhouseLogStore) DeleteNetworkQualitySamplesBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.chDeleteMatching(ctx, analyticsmodel.NetworkQualitySample{}.TableName(), "captured_at < ?", cutoff.UTC())
}

func (s *clickhouseLogStore) DeleteAllDNSMetricSnapshots(ctx context.Context) (int64, error) {
	return s.chTruncateTable(ctx, analyticsmodel.DNSMetricSnapshot{}.TableName())
}

func (s *clickhouseLogStore) DeleteDNSMetricSnapshotsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.chDeleteMatching(ctx, analyticsmodel.DNSMetricSnapshot{}.TableName(), "captured_at < ?", cutoff.UTC())
}
