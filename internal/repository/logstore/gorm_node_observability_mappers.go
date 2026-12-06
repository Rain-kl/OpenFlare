// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

//nolint:dupl // bidirectional struct field mapping between model and analyticsmodel
func toAnalyticsNodeMetricSnapshot(record *model.OpenFlareMetricSnapshot) analyticsmodel.NodeMetricSnapshot {
	return analyticsmodel.NodeMetricSnapshot{
		ID:                uint64(record.ID),
		NodeID:            record.NodeID,
		CapturedAt:        record.CapturedAt,
		CPUUsagePercent:   record.CPUUsagePercent,
		GPUUsagePercent:   record.GPUUsagePercent,
		MemoryUsedBytes:   record.MemoryUsedBytes,
		MemoryTotalBytes:  record.MemoryTotalBytes,
		SwapUsedBytes:     record.SwapUsedBytes,
		SwapTotalBytes:    record.SwapTotalBytes,
		Load1:             record.Load1,
		Load5:             record.Load5,
		Load15:            record.Load15,
		Temp:              record.Temp,
		StorageUsedBytes:  record.StorageUsedBytes,
		StorageTotalBytes: record.StorageTotalBytes,
		DiskReadBytes:     record.DiskReadBytes,
		DiskWriteBytes:    record.DiskWriteBytes,
		NetIn:             record.NetIn,
		NetOut:            record.NetOut,
		NetworkTxBytes:    record.NetworkTxBytes,
		NetworkRxBytes:    record.NetworkRxBytes,
		ProcessCount:      clampInt32(record.ProcessCount),
		TCPConnections:    clampInt32(record.TCPConnections),
		UDPConnections:    clampInt32(record.UDPConnections),
		UptimeSeconds:     record.UptimeSeconds,
		CreatedAt:         record.CreatedAt,
	}
}

//nolint:dupl // bidirectional struct field mapping between model and analyticsmodel
func fromAnalyticsNodeMetricSnapshots(rows []analyticsmodel.NodeMetricSnapshot) []*model.OpenFlareMetricSnapshot {
	result := make([]*model.OpenFlareMetricSnapshot, len(rows))
	for index, row := range rows {
		result[index] = &model.OpenFlareMetricSnapshot{
			ID:                uint(row.ID),
			NodeID:            row.NodeID,
			CapturedAt:        row.CapturedAt,
			CPUUsagePercent:   row.CPUUsagePercent,
			GPUUsagePercent:   row.GPUUsagePercent,
			MemoryUsedBytes:   row.MemoryUsedBytes,
			MemoryTotalBytes:  row.MemoryTotalBytes,
			SwapUsedBytes:     row.SwapUsedBytes,
			SwapTotalBytes:    row.SwapTotalBytes,
			Load1:             row.Load1,
			Load5:             row.Load5,
			Load15:            row.Load15,
			Temp:              row.Temp,
			StorageUsedBytes:  row.StorageUsedBytes,
			StorageTotalBytes: row.StorageTotalBytes,
			DiskReadBytes:     row.DiskReadBytes,
			DiskWriteBytes:    row.DiskWriteBytes,
			NetIn:             row.NetIn,
			NetOut:            row.NetOut,
			NetworkTxBytes:    row.NetworkTxBytes,
			NetworkRxBytes:    row.NetworkRxBytes,
			ProcessCount:      int(row.ProcessCount),
			TCPConnections:    int(row.TCPConnections),
			UDPConnections:    int(row.UDPConnections),
			UptimeSeconds:     row.UptimeSeconds,
			CreatedAt:         row.CreatedAt,
		}
	}
	return result
}

func toAnalyticsNodePingRecord(record *model.OpenFlarePingRecord) analyticsmodel.NodePingRecord {
	return analyticsmodel.NodePingRecord{
		ID:         record.ID,
		NodeID:     record.NodeID,
		TaskID:     uint64(record.TaskID),
		RecordedAt: record.RecordedAt,
		Value:      clampInt32(record.Value),
		CreatedAt:  record.CreatedAt,
	}
}

func fromAnalyticsNodePingRecords(rows []analyticsmodel.NodePingRecord) []*model.OpenFlarePingRecord {
	result := make([]*model.OpenFlarePingRecord, len(rows))
	for index, row := range rows {
		result[index] = &model.OpenFlarePingRecord{
			ID:         row.ID,
			NodeID:     row.NodeID,
			TaskID:     uint(row.TaskID),
			RecordedAt: row.RecordedAt,
			Value:      int(row.Value),
			CreatedAt:  row.CreatedAt,
		}
	}
	return result
}

func toAnalyticsNetworkQualitySample(record *model.OpenFlareNetworkQualitySample) analyticsmodel.NetworkQualitySample {
	ipFamily := strings.ToLower(strings.TrimSpace(record.IPFamily))
	if ipFamily == "" {
		ipFamily = "unknown"
	}
	statsVersion := int32(record.StatsVersion) //nolint:gosec // small schema version integer
	if statsVersion <= 0 {
		statsVersion = int32(model.NetworkQualityStatsVersionLegacy)
	}
	return analyticsmodel.NetworkQualitySample{
		ID:                  record.ID,
		NodeID:              strings.TrimSpace(record.NodeID),
		NodeASN:             record.NodeASN,
		ClientASN:           record.ClientASN,
		ClientCountry:       strings.TrimSpace(record.ClientCountry),
		ClientRegion:        strings.TrimSpace(record.ClientRegion),
		IPFamily:            ipFamily,
		StatsVersion:        statsVersion,
		Source:              strings.TrimSpace(record.Source),
		SampleCount:         clampInt32(record.SampleCount),
		RTTMinMs:            record.RTTMinMs,
		RTTP50Ms:            record.RTTP50Ms,
		RTTP95Ms:            record.RTTP95Ms,
		RTTHist:             record.RTTHist,
		PrefixSketch:        record.PrefixSketch,
		DistinctPrefixCount: clampInt32(record.DistinctPrefixCount),
		ClientLat:           record.ClientLat,
		ClientLon:           record.ClientLon,
		GeoAccuracyKm:       record.GeoAccuracyKm,
		GeoSource:           strings.TrimSpace(record.GeoSource),
		RetransRate:         record.RetransRate,
		LossRate:            record.LossRate,
		HopCount:            clampInt32(record.HopCount),
		CapturedAt:          record.CapturedAt,
		CreatedAt:           record.CreatedAt,
	}
}

func toAnalyticsDNSMetricSnapshot(record *model.OpenFlareDNSMetricSnapshot) analyticsmodel.DNSMetricSnapshot {
	return analyticsmodel.DNSMetricSnapshot{
		ID:                 record.ID,
		InstanceID:         strings.TrimSpace(record.InstanceID),
		CapturedAt:         record.CapturedAt,
		QueriesTotal:       record.QueriesTotal,
		QueriesSuccess:     record.QueriesSuccess,
		QueriesNXDomain:    record.QueriesNXDomain,
		QueriesServFail:    record.QueriesServFail,
		QueriesRateLimited: record.QueriesRateLimited,
		QPS:                record.QPS,
		LatencyP50Ms:       record.LatencyP50Ms,
		LatencyP95Ms:       record.LatencyP95Ms,
		LatencyP99Ms:       record.LatencyP99Ms,
		CacheHitRatio:      record.CacheHitRatio,
		SnapshotVersion:    record.SnapshotVersion,
		CPUUsagePercent:    record.CPUUsagePercent,
		MemoryUsagePercent: record.MemoryUsagePercent,
		CreatedAt:          record.CreatedAt,
	}
}
