// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// InstanceSummary contains cluster-wide DNS instance counts and load aggregates.
type InstanceSummary struct {
	Total            int
	Online           int
	TotalQPS         float64
	AvgP50Ms         float64
	AvgP95Ms         float64
	AvgP99Ms         float64
	AvgCacheHitRatio float64
}

// SummarizeInstances aggregates the non-rounded telemetry from online DNS instances.
func SummarizeInstances(ctx context.Context, now time.Time) (InstanceSummary, error) {
	instances, err := store.ListDNSInstances(ctx)
	if err != nil {
		return InstanceSummary{}, err
	}
	out := InstanceSummary{Total: len(instances)}
	var p50Sum, p95Sum, p99Sum, cacheSum float64
	var qpsWeightedCache float64
	for i := range instances {
		inst := &instances[i]
		if computeInstanceStatus(inst, now) == model.DNSInstanceStatusOnline {
			out.Online++
			out.TotalQPS += inst.QPS
			p50Sum += inst.P50Ms
			p95Sum += inst.P95Ms
			p99Sum += inst.P99Ms
			cacheSum += inst.CacheHitRatio
			qpsWeightedCache += inst.CacheHitRatio * inst.QPS
		}
	}
	if out.Online > 0 {
		out.AvgP50Ms = round4(p50Sum / float64(out.Online))
		out.AvgP95Ms = round4(p95Sum / float64(out.Online))
		out.AvgP99Ms = round4(p99Sum / float64(out.Online))
		if out.TotalQPS > 0 {
			out.AvgCacheHitRatio = round4(qpsWeightedCache / out.TotalQPS)
		} else {
			out.AvgCacheHitRatio = round4(cacheSum / float64(out.Online))
		}
	}
	out.TotalQPS = round4(out.TotalQPS)
	return out, nil
}
