// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

const (
	defaultMetricsWindowHours = 24
	shortMetricsWindowHours   = 1
	shortMetricsBucketWindow  = 5 * time.Minute
)

// MetricQuery specifies filter parameters for Compute runtime execution metrics.
type MetricQuery struct {
	Hours        int    `form:"hours" binding:"omitempty,oneof=1 24 168"`
	DeploymentID uint   `form:"deployment_id"`
	NodeID       string `form:"node_id" binding:"omitempty,max=100"`
}

// QueryMetrics returns executor execution counters grouped by time for projectID.
func QueryMetrics(ctx context.Context, projectID uint, filter MetricQuery) ([]analytics.ComputeMetricBucket, error) {
	ctx = db.WithPrimaryReads(ctx)
	if _, err := GetProject(ctx, projectID); err != nil {
		return nil, err
	}
	if filter.Hours == 0 {
		filter.Hours = defaultMetricsWindowHours
	}
	bucket := time.Hour
	if filter.Hours == shortMetricsWindowHours {
		bucket = shortMetricsBucketWindow
	}
	ls, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return ls.Observability.ComputeMetricBuckets(ctx, analytics.ComputeMetricQuery{
		ProjectID:     projectID,
		DeploymentID:  filter.DeploymentID,
		NodeID:        filter.NodeID,
		Since:         time.Now().UTC().Add(-time.Duration(filter.Hours) * time.Hour),
		BucketSeconds: int64(bucket / time.Second),
	})
}
