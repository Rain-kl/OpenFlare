// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package observability

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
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

// RecordHostMetrics records a reported host sample through the active Logstore.
func RecordHostMetrics(ctx context.Context, nodeID string, snapshot *protocol.NodeMetricSnapshot, reportedAt time.Time) error {
	if snapshot == nil {
		return nil
	}
	record := &model.OpenFlareMetricSnapshot{
		NodeID:            nodeID,
		CapturedAt:        timeFromUnix(snapshot.CapturedAtUnix, reportedAt),
		CPUUsagePercent:   snapshot.CPUUsagePercent,
		GPUUsagePercent:   snapshot.GPUUsagePercent,
		MemoryUsedBytes:   snapshot.MemoryUsedBytes,
		MemoryTotalBytes:  snapshot.MemoryTotalBytes,
		SwapUsedBytes:     snapshot.SwapUsedBytes,
		SwapTotalBytes:    snapshot.SwapTotalBytes,
		Load1:             snapshot.Load1,
		Load5:             snapshot.Load5,
		Load15:            snapshot.Load15,
		Temp:              snapshot.Temp,
		StorageUsedBytes:  snapshot.StorageUsedBytes,
		StorageTotalBytes: snapshot.StorageTotalBytes,
		DiskReadBytes:     snapshot.DiskReadBytes,
		DiskWriteBytes:    snapshot.DiskWriteBytes,
		NetIn:             snapshot.NetIn,
		NetOut:            snapshot.NetOut,
		NetworkRxBytes:    snapshot.NetTotalDown,
		NetworkTxBytes:    snapshot.NetTotalUp,
		ProcessCount:      snapshot.ProcessCount,
		TCPConnections:    snapshot.TCPConnections,
		UDPConnections:    snapshot.UDPConnections,
		UptimeSeconds:     snapshot.UptimeSeconds,
	}
	sink, err := logstore.Active(ctx)
	if err != nil {
		return err
	}
	return sink.Observability.InsertMetricSnapshot(ctx, record)
}
