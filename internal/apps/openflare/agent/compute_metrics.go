// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"errors"
	"time"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

func recordComputeMetrics(ctx context.Context, node *cpnode.OpenFlareNode, samples []analytics.ComputeExecutionSample, reportedAt time.Time) {
	if len(samples) == 0 || len(samples) > 64 {
		return
	}
	ids := make([]uint, 0, len(samples))
	for _, sample := range samples {
		ids = append(ids, sample.DeploymentID)
	}
	projects, err := cpcompute.ListMetricProjects(ctx, node.ID, ids)
	if err != nil {
		logger.WarnF(ctx, "compute metrics assignments for %s: %v", node.NodeID, err)
		return
	}
	store, err := logstore.Active(ctx)
	if err != nil {
		logger.WarnF(ctx, "compute metrics storage for %s: %v", node.NodeID, err)
		return
	}
	for _, sample := range samples {
		projectID, assigned := projects[sample.DeploymentID]
		if !assigned || sample.Executions == 0 || sample.Executions > 1_000_000_000 ||
			sample.Failures > sample.Executions || sample.Cancelled > sample.Executions-sample.Failures ||
			sample.ElapsedMicros > sample.Executions*2_000_000 || sample.CPUMicros > sample.ElapsedMicros {
			continue
		}
		delete(projects, sample.DeploymentID)
		if err := store.Observability.InsertComputeMetricSnapshot(ctx, analytics.ComputeMetricSnapshot{
			ProjectID: projectID, NodeID: node.NodeID, CapturedAt: reportedAt.UTC(), ComputeExecutionSample: sample,
		}); err != nil {
			if !errors.Is(err, logstore.ErrMigrating) {
				logger.WarnF(ctx, "queue compute metrics from %s: %v", node.NodeID, err)
			}
			return
		}
	}
}
