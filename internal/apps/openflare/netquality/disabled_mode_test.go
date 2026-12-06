// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netquality

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/qualityapi"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDisabledNetworkQualityZeroAllocationAndZeroQualityWrites(t *testing.T) {
	cleanup := setupNetQualityTestDB(t)
	defer cleanup()
	t.Cleanup(func() {
		_ = settings.InvalidateSystemConfigCache(context.Background(), model.ConfigKeyNetworkQualityEnabled)
	})

	ctx := context.Background()
	require.NoError(t, settings.SaveOrUpdateBusinessSystemConfig(ctx, model.ConfigKeyNetworkQualityEnabled, "false"))

	now := time.Now().UTC()
	lat := 22.3193
	lon := 114.1694
	require.NoError(t, cpnode.CreateNode(ctx, &cpnode.OpenFlareNode{
		NodeID:       "edge-disabled-1",
		Name:         "Edge Disabled 1",
		IP:           "203.0.113.10",
		ASN:          13335,
		Status:       "online",
		NodeType:     "edge_node",
		GeoLatitude:  &lat,
		GeoLongitude: &lon,
		LastSeenAt:   &now,
	}))
	require.NoError(t, networkquality.CreateOpenFlareProbeTarget(ctx, &networkquality.OpenFlareProbeTarget{
		Name:       "Target 1",
		IP:         "8.8.8.8",
		IPFamily:   pkgnetintel.IPFamilyIPv4,
		ProbeProto: networkquality.ProbeProtoICMP,
		ASN:        15169,
		TargetType: networkquality.ProbeTargetTypeAnchor,
		Enabled:    true,
	}))
	_, err := networkquality.ReplaceOpenFlareNetworkQualityMatrixSnapshot(ctx, []*networkquality.OpenFlareNetworkQualityMatrix{
		{
			NodeID:           "edge-disabled-1",
			NodeASN:          13335,
			ClientASN:        4134,
			ClientCountry:    "CN",
			IPFamily:         pkgnetintel.IPFamilyIPv4,
			AggregationLevel: networkquality.QualityAggregationLevelCountry,
			EffectiveRTTMs:   15.0,
			Confidence:       0.9,
			QualityScore:     90.0,
			DataSource:       networkquality.QualityMatrixDataSourceMeasured,
			LastObservedAt:   &now,
		},
	}, now.Add(-time.Hour))
	require.NoError(t, err)

	// 1. Passive collector allocates 0 buckets when disabled.
	RecordPassiveSampleInput(ctx, PassiveSampleInput{
		NodeID:        "edge-disabled-1",
		ClientIP:      "3.3.3.3",
		ClientASN:     4134,
		ClientCountry: "CN",
		IPFamily:      pkgnetintel.IPFamilyIPv4,
		TCPRTTUs:      25000,
	})
	assert.Zero(t, GetPassiveCollectorStats().ActiveBuckets)

	// Any leftover buckets are discarded without writing samples on FlushNow or ReleaseMemory.
	defaultCollector.mu.Lock()
	defaultCollector.buckets[passiveBucketKey{nodeID: "edge-disabled-1", clientASN: 4134}] = &passiveBucket{
		sampleCount: 1,
		minRTTUs:    1000,
	}
	defaultCollector.mu.Unlock()
	require.NoError(t, FlushNow(ctx))
	assert.Zero(t, GetPassiveCollectorStats().ActiveBuckets)

	defaultCollector.mu.Lock()
	defaultCollector.buckets[passiveBucketKey{nodeID: "edge-disabled-1", clientASN: 4134}] = &passiveBucket{sampleCount: 1}
	defaultCollector.mu.Unlock()
	ReleaseMemory()
	assert.Zero(t, GetPassiveCollectorStats().ActiveBuckets)

	// 2. Rollup and AutoProbe short-circuit.
	rollupSummary, err := RunRollup(ctx)
	require.NoError(t, err)
	assert.True(t, rollupSummary.Skipped)
	assert.Zero(t, rollupSummary.SamplesRead)

	probeSummary, err := RunAutoProbe(ctx)
	require.NoError(t, err)
	assert.False(t, probeSummary.Enabled)
	assert.Zero(t, probeSummary.Dispatched)

	// 3. QualityProvider avoids loading matrix snapshot and falls back cleanly.
	provider := NewQualityProvider()
	qNode := provider.EvaluateNode(ctx, "edge-disabled-1", qualityapi.ClientProfile{
		ASN:        4134,
		CountryISO: "CN",
		IPFamily:   pkgnetintel.IPFamilyIPv4,
	})
	assert.Equal(t, qualityapi.SourceTierGeoPrior, qNode.SourceTier)
	assert.Nil(t, provider.snapshot.Load())

	qBatch := provider.EvaluateNodes(ctx, []string{"edge-disabled-1"}, qualityapi.ClientProfile{
		ASN:        4134,
		CountryISO: "CN",
		IPFamily:   pkgnetintel.IPFamilyIPv4,
	})
	assert.Equal(t, qualityapi.SourceTierGeoPrior, qBatch["edge-disabled-1"].SourceTier)
	assert.Nil(t, provider.snapshot.Load())

	snap, err := provider.ExportSnapshot(ctx, []string{"edge-disabled-1"})
	require.NoError(t, err)
	assert.Equal(t, "fallback_prior", snap.ProviderName)
	assert.Empty(t, snap.Entries)

	// 4. Probe ingestion: manual traceroute preserves history record only; auto traceroute & ping_batch skip all writes.
	avgHop := 12.0
	IngestProbeResult(ctx, "edge-disabled-1", protocol.NetProbeResultPayload{
		ProbeID: "manual-trace-1",
		Kind:    "traceroute",
		Traceroute: &protocol.TracerouteResult{
			Target:     "1.1.1.1",
			ResolvedIP: "1.1.1.1",
			Protocol:   "icmp",
			HopCount:   2,
			Reached:    true,
			TotalRTTMs: 18.5,
			Hops: []protocol.TracerouteHop{
				{TTL: 1, IP: "100.64.0.1", AvgMs: &avgHop},
				{TTL: 2, IP: "1.1.1.1", AvgMs: &avgHop},
			},
		},
	})
	IngestProbeResult(ctx, "edge-disabled-1", protocol.NetProbeResultPayload{
		ProbeID: autoProbeIDPrefix + "trace-1",
		Kind:    "traceroute",
		Traceroute: &protocol.TracerouteResult{
			Target:     "8.8.8.8",
			ResolvedIP: "8.8.8.8",
			Protocol:   "icmp",
			HopCount:   1,
			Reached:    true,
			TotalRTTMs: 15.0,
		},
	})
	IngestProbeResult(ctx, "edge-disabled-1", protocol.NetProbeResultPayload{
		ProbeID: "manual-ping-1",
		Kind:    "ping_batch",
		Ping: &protocol.PingBatchResult{
			Target:     "1.1.1.1",
			ResolvedIP: "1.1.1.1",
			Protocol:   "icmp",
			Sent:       4,
			Received:   4,
			AvgMs:      11.2,
		},
	})

	var traceCount, edgeCount, stateCount int64
	require.NoError(t, db.DB(ctx).Model(&fixtures.OpenFlareTracerouteRecord{}).Count(&traceCount).Error)
	require.NoError(t, db.DB(ctx).Model(&fixtures.OpenFlareASTopologyEdge{}).Count(&edgeCount).Error)
	require.NoError(t, db.DB(ctx).Model(&fixtures.OpenFlareProbeTargetState{}).Count(&stateCount).Error)
	assert.EqualValues(t, 1, traceCount, "only manual traceroute history should be persisted")
	assert.Zero(t, edgeCount, "topology edges must not be persisted when disabled")
	assert.Zero(t, stateCount, "probe target backoff states must not be persisted when disabled")

	samples, err := networkquality.ListOpenFlareNetworkQualitySamplesSince(ctx, now.Add(-time.Hour), 100)
	require.NoError(t, err)
	assert.Empty(t, samples, "no passive or active quality samples may be persisted when disabled")
}
