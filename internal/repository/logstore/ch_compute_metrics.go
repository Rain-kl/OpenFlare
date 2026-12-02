// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package logstore

import (
	"context"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseLogStore) InsertComputeMetricSnapshot(ctx context.Context, row analytics.ComputeMetricSnapshot) error {
	return enqueueComputeMetric(ctx, s.ensureWritable, row)
}

func (s *clickhouseLogStore) BatchInsertComputeMetricSnapshots(ctx context.Context, rows []analytics.ComputeMetricSnapshot) error {
	var model analytics.ComputeMetricSnapshot
	sql := "INSERT INTO " + model.TableName() + " (" + model.InsertColumns() + ")"
	return chBatchInsert(ctx, s, sql, len(rows), func(batch driver.Batch, _ time.Time) error {
		for i := range rows {
			row := &rows[i]
			if row.ID == 0 {
				row.ID = idgen.NextUint64ID()
			}
			if err := batch.Append(row.ID, uint64(row.ProjectID), row.NodeID, row.CapturedAt.UTC(), uint64(row.DeploymentID),
				row.Executions, row.Failures, row.Cancelled, row.CPUMicros, row.ElapsedMicros); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *clickhouseLogStore) ComputeMetricBuckets(ctx context.Context, filter analytics.ComputeMetricQuery) ([]analytics.ComputeMetricBucket, error) {
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	bucket := fmt.Sprintf("toInt64(intDiv(toUnixTimestamp(captured_at), %d) * %d)", filter.BucketSeconds, filter.BucketSeconds)
	sql := "SELECT " + bucket + " AS bucket_epoch, " + computeMetricSums + " FROM of_compute_metric_snapshots WHERE project_id = ? AND captured_at >= ?"
	args := []any{uint64(filter.ProjectID), filter.Since.UTC()}
	if filter.DeploymentID != 0 {
		sql += " AND deployment_id = ?"
		args = append(args, uint64(filter.DeploymentID))
	}
	if filter.NodeID != "" {
		sql += " AND node_id = ?"
		args = append(args, filter.NodeID)
	}
	rows, err := conn.Query(ctx, sql+" GROUP BY bucket_epoch ORDER BY bucket_epoch", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]analytics.ComputeMetricBucket, 0)
	for rows.Next() {
		var row analytics.ComputeMetricBucket
		if err := rows.Scan(&row.BucketEpoch, &row.Executions, &row.Failures, &row.Cancelled, &row.CPUMicros, &row.ElapsedMicros); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *clickhouseLogStore) ListComputeMetricSnapshotsForMigration(ctx context.Context, afterID uint64, limit int) ([]analytics.ComputeMetricSnapshot, error) {
	var model analytics.ComputeMetricSnapshot
	return chListForMigration(ctx, afterID, limit, model.TableName(), model.InsertColumns(), func(rows driver.Rows) ([]analytics.ComputeMetricSnapshot, error) {
		var out []analytics.ComputeMetricSnapshot
		for rows.Next() {
			var row analytics.ComputeMetricSnapshot
			var project, deployment uint64
			if err := rows.Scan(&row.ID, &project, &row.NodeID, &row.CapturedAt, &deployment,
				&row.Executions, &row.Failures, &row.Cancelled, &row.CPUMicros, &row.ElapsedMicros); err != nil {
				return nil, err
			}
			row.ProjectID, row.DeploymentID = uint(project), uint(deployment)
			out = append(out, row)
		}
		return out, rows.Err()
	})
}

func (s *clickhouseLogStore) DeleteAllComputeMetricSnapshots(ctx context.Context) (int64, error) {
	return s.chTruncateTable(ctx, analytics.ComputeMetricSnapshot{}.TableName())
}

func (s *clickhouseLogStore) DeleteComputeMetricSnapshotsBefore(ctx context.Context, _ time.Time) (int64, error) {
	return s.chMaterializeTableTTL(ctx, analytics.ComputeMetricSnapshot{}.TableName(), "captured_at", chTableTTLDaysComputeMetricSnapshots)
}
