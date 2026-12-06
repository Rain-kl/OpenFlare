// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"sort"
	"strings"
	"time"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

const (
	overviewWindow1h           = "1h"
	overviewWindow6h           = "6h"
	overviewWindow24h          = "24h"
	overviewWindow7d           = "7d"
	maxOverviewMetricSnapshots = 1000
	overviewHours6             = 6
	overviewHours24            = 24
	overviewDays7              = 7
)

// OverviewSeriesPoint represents one aggregated DNS metrics point for overview charts.
type OverviewSeriesPoint struct {
	Timestamp     time.Time `json:"timestamp"`
	QPS           float64   `json:"qps"`
	LatencyP50Ms  float64   `json:"latency_p50_ms"`
	LatencyP95Ms  float64   `json:"latency_p95_ms"`
	LatencyP99Ms  float64   `json:"latency_p99_ms"`
	CacheHitRatio float64   `json:"cache_hit_ratio"`
	QueriesTotal  uint64    `json:"queries_total"`
	QueriesError  uint64    `json:"queries_error"`
}

// OverviewResult aggregates SmartDNS cluster KPIs, snapshot state, and latency/QPS timeseries.
type OverviewResult struct {
	Enabled          bool                  `json:"enabled"`
	DelegationDomain string                `json:"delegation_domain"`
	TotalInstances   int                   `json:"total_instances"`
	OnlineInstances  int                   `json:"online_instances"`
	TotalQPS         float64               `json:"total_qps"`
	AvgP50Ms         float64               `json:"avg_p50_ms"`
	AvgP95Ms         float64               `json:"avg_p95_ms"`
	AvgP99Ms         float64               `json:"avg_p99_ms"`
	AvgCacheHitRatio float64               `json:"avg_cache_hit_ratio"`
	ActivePolicies   int                   `json:"active_policies"`
	ManagedDomains   int                   `json:"managed_domains"`
	SnapshotVersion  uint64                `json:"snapshot_version"`
	SnapshotETag     string                `json:"snapshot_etag"`
	Window           string                `json:"window"`
	Series           []OverviewSeriesPoint `json:"series"`
}

// GetOverview collects cluster-wide SmartDNS telemetry and time-series metrics.
func GetOverview(ctx context.Context, instanceID, window string) (*OverviewResult, error) {
	settings := readSmartDNSSettingsMap(ctx)
	now := time.Now().UTC()
	instanceStats, err := cpdns.SummarizeInstances(ctx, now)
	if err != nil {
		return nil, err
	}
	policyCount, err := cpdns.CountActivePolicies(ctx)
	if err != nil {
		return nil, err
	}

	out := &OverviewResult{
		Enabled:          settings.Enabled,
		DelegationDomain: settings.DelegationDomain,
		TotalInstances:   instanceStats.Total,
		OnlineInstances:  instanceStats.Online,
		TotalQPS:         instanceStats.TotalQPS,
		AvgP50Ms:         instanceStats.AvgP50Ms,
		AvgP95Ms:         instanceStats.AvgP95Ms,
		AvgP99Ms:         instanceStats.AvgP99Ms,
		AvgCacheHitRatio: instanceStats.AvgCacheHitRatio,
		ActivePolicies:   policyCount,
		Window:           normalizeOverviewWindow(window),
		Series:           []OverviewSeriesPoint{},
	}

	if bundle := defaultSnapshotManager.Current(); bundle != nil {
		out.SnapshotVersion = bundle.Envelope.Version
		out.SnapshotETag = bundle.ETag
		domainSet := make(map[string]struct{})
		for _, r := range bundle.Envelope.DomainRoutes {
			if r.TargetHost != "" {
				domainSet[r.TargetHost] = struct{}{}
			}
			for _, m := range r.MemberDomains {
				if m != "" {
					domainSet[m] = struct{}{}
				}
			}
		}
		out.ManagedDomains = len(domainSet)
	}

	since := now.Add(-overviewWindowDuration(out.Window))
	if store, sErr := logstore.Active(ctx); sErr == nil && store != nil {
		if rows, lErr := store.Observability.ListDNSMetricSnapshots(ctx, strings.TrimSpace(instanceID), since, maxOverviewMetricSnapshots); lErr == nil {
			series := aggregateOverviewSeries(rows)
			out.Series = series
		}
	}
	return out, nil
}

func aggregateOverviewSeries(rows []analyticsmodel.DNSMetricSnapshot) []OverviewSeriesPoint {
	if len(rows) == 0 {
		return []OverviewSeriesPoint{}
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].CapturedAt.Before(rows[j].CapturedAt)
	})
	points := make([]OverviewSeriesPoint, 0, len(rows))
	for _, r := range rows {
		points = append(points, OverviewSeriesPoint{
			Timestamp:     r.CapturedAt.UTC(),
			QPS:           round4(r.QPS),
			LatencyP50Ms:  round4(r.LatencyP50Ms),
			LatencyP95Ms:  round4(r.LatencyP95Ms),
			LatencyP99Ms:  round4(r.LatencyP99Ms),
			CacheHitRatio: round4(r.CacheHitRatio),
			QueriesTotal:  r.QueriesTotal,
			QueriesError:  r.QueriesNXDomain + r.QueriesServFail + r.QueriesRateLimited,
		})
	}
	return points
}

func normalizeOverviewWindow(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case overviewWindow6h:
		return overviewWindow6h
	case overviewWindow24h:
		return overviewWindow24h
	case overviewWindow7d:
		return overviewWindow7d
	default:
		return overviewWindow1h
	}
}

func overviewWindowDuration(window string) time.Duration {
	switch window {
	case overviewWindow6h:
		return overviewHours6 * time.Hour
	case overviewWindow24h:
		return overviewHours24 * time.Hour
	case overviewWindow7d:
		return overviewDays7 * overviewHours24 * time.Hour
	default:
		return time.Hour
	}
}
