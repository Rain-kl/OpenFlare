// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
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

// ListMetricSnapshotsSince returns raw metric snapshots recorded since the given cutoff.
func ListMetricSnapshotsSince(ctx context.Context, nodeID string, since time.Time, limit int) ([]*model.OpenFlareMetricSnapshot, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.Observability.ListMetricSnapshots(ctx, nodeID, since, limit)
}

// ListLatestMetricSnapshotsSince returns the newest metric snapshot per node since the cutoff.
func ListLatestMetricSnapshotsSince(ctx context.Context, nodeID string, since time.Time) ([]*model.OpenFlareMetricSnapshot, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.Observability.ListLatestMetricSnapshots(ctx, nodeID, since)
}

// NodeMetricBuckets returns per-node bucketed host resource sums and sample presence counts.
func NodeMetricBuckets(ctx context.Context, nodeIDs []string, since, until time.Time, bucketSeconds int64) ([]analyticsmodel.NodeMetricPerformanceBucket, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.Observability.NodeMetricBuckets(ctx, nodeIDs, since, until, bucketSeconds)
}

// ListAccessLogHourlySince returns hourly access-log rollups since the cutoff.
func ListAccessLogHourlySince(ctx context.Context, nodeID string, since time.Time) ([]*model.OpenFlareAccessLogHourly, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.Observability.ListAccessLogHourly(ctx, nodeID, since)
	if err != nil {
		return nil, err
	}
	result := make([]*model.OpenFlareAccessLogHourly, len(rows))
	for index, row := range rows {
		result[index] = &model.OpenFlareAccessLogHourly{
			NodeID:        row.NodeID,
			Hour:          row.Hour,
			Host:          row.Host,
			RequestCount:  row.RequestCount,
			ErrorCount:    row.ErrorCount,
			BytesSent:     row.BytesSent,
			RequestLength: row.RequestLength,
		}
	}
	return result, nil
}

// ListMetricHourlySince returns hourly metric rollups since the cutoff.
func ListMetricHourlySince(ctx context.Context, nodeID string, since time.Time) ([]*model.OpenFlareMetricHourly, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.Observability.ListMetricHourly(ctx, nodeID, since)
	if err != nil {
		return nil, err
	}
	result := make([]*model.OpenFlareMetricHourly, len(rows))
	for index, row := range rows {
		result[index] = &model.OpenFlareMetricHourly{
			Hour:                      row.Hour,
			AverageCPUUsagePercent:    row.AverageCPUUsagePercent,
			AverageMemoryUsagePercent: row.AverageMemoryUsagePercent,
			NetworkRxBytes:            row.NetworkRxBytes,
			NetworkTxBytes:            row.NetworkTxBytes,
			DiskReadBytes:             row.DiskReadBytes,
			DiskWriteBytes:            row.DiskWriteBytes,
			ReportedNodes:             row.ReportedNodes,
		}
	}
	return result, nil
}
