// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package observability

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// NodeMetric projects the latest resource use and connection count for a node.
type NodeMetric struct {
	CapturedAt        time.Time
	CPUUsagePercent   float64
	MemoryUsedBytes   int64
	MemoryTotalBytes  int64
	StorageUsedBytes  int64
	StorageTotalBytes int64
	NetIn             int64
	NetOut            int64
	TCPConnections    int64
}

// LatestNodeMetrics returns one recent sample per requested node through the active logstore.
func LatestNodeMetrics(ctx context.Context, nodeIDs []string, since time.Time) (map[string]NodeMetric, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.Observability.ListLatestMetricSnapshotsByNodeIDs(ctx, nodeIDs, since)
	if err != nil {
		return nil, err
	}
	out := make(map[string]NodeMetric, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out[row.NodeID] = NodeMetric{
			CapturedAt: row.CapturedAt, CPUUsagePercent: row.CPUUsagePercent,
			MemoryUsedBytes: row.MemoryUsedBytes, MemoryTotalBytes: row.MemoryTotalBytes,
			StorageUsedBytes: row.StorageUsedBytes, StorageTotalBytes: row.StorageTotalBytes,
			NetIn: row.NetIn, NetOut: row.NetOut, TCPConnections: int64(row.TCPConnections),
		}
	}
	return out, nil
}
