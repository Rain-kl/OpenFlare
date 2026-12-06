// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

const computeMetricSums = `sum(executions) AS executions, sum(failures) AS failures,
	sum(cancelled) AS cancelled, sum(cpu_micros) AS cpu_micros, sum(elapsed_micros) AS elapsed_micros`

func (s *gormLogStore) InsertComputeMetricSnapshot(ctx context.Context, row analytics.ComputeMetricSnapshot) error {
	return enqueueComputeMetric(ctx, s.ensureWritable, row)
}

func enqueueComputeMetric(ctx context.Context, ensureWritable func(context.Context) error, row analytics.ComputeMetricSnapshot) error {
	if err := ensureWritable(ctx); err != nil {
		return err
	}
	if queue := currentObservabilityHooks().QueueComputeMetricSnapshot; queue != nil {
		queue(row)
	}
	return nil
}

func (s *gormLogStore) BatchInsertComputeMetricSnapshots(ctx context.Context, rows []analytics.ComputeMetricSnapshot) error {
	return batchInsertAnalyticsRows(ctx, s, rows, func(row *analytics.ComputeMetricSnapshot, _ time.Time) {
		if row.ID == 0 {
			row.ID = idgen.NextUint64ID()
		}
	})
}

func (s *gormLogStore) ComputeMetricBuckets(ctx context.Context, filter analytics.ComputeMetricQuery) ([]analytics.ComputeMetricBucket, error) {
	conn := s.db.WithContext(ctx)
	bucket := timeBucketSQL(conn, "captured_at", filter.BucketSeconds)
	q := conn.Model(&analytics.ComputeMetricSnapshot{}).
		Select(bucket+" AS bucket_epoch, "+computeMetricSums).
		Where("project_id = ? AND captured_at >= ?", filter.ProjectID, filter.Since.UTC())
	if filter.DeploymentID != 0 {
		q = q.Where("deployment_id = ?", filter.DeploymentID)
	}
	if filter.NodeID != "" {
		q = q.Where("node_id = ?", filter.NodeID)
	}
	rows := make([]analytics.ComputeMetricBucket, 0)
	err := q.Group(bucket).Order("bucket_epoch").Scan(&rows).Error
	return rows, err
}

func (s *gormLogStore) ListComputeMetricSnapshotsForMigration(ctx context.Context, afterID uint64, limit int) ([]analytics.ComputeMetricSnapshot, error) {
	return gormListForMigration[analytics.ComputeMetricSnapshot](ctx, s.db, afterID, limit)
}

func (s *gormLogStore) DeleteAllComputeMetricSnapshots(ctx context.Context) (int64, error) {
	return gormDeleteAll(ctx, s, &analytics.ComputeMetricSnapshot{})
}

func (s *gormLogStore) DeleteComputeMetricSnapshotsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return gormDeleteBefore(ctx, s, &analytics.ComputeMetricSnapshot{}, "captured_at < ?", cutoff.UTC())
}
