// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netquality

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/qualityapi"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"
	nqtypes "github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/types"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQualityProviderMapsTiersLossAndExportsCompactSnapshot(t *testing.T) {
	cleanup := setupNetQualityTestDB(t)
	defer cleanup()
	ctx := context.Background()

	latNode := 22.3193
	lonNode := 114.1694
	latClient := 23.1291
	lonClient := 113.2644
	now := time.Now().UTC()

	require.NoError(t, cpnode.CreateNode(ctx, &cpnode.OpenFlareNode{
		NodeID:       "hk-1",
		OwnerUserID:  1,
		Name:         "HK Edge",
		IP:           "203.0.113.10",
		ASN:          4809,
		GeoLatitude:  &latNode,
		GeoLongitude: &lonNode,
		GeoSource:    pkgnetintel.GeoSourceCity,
		Status:       "online",
	}))
	require.NoError(t, cpnode.CreateNode(ctx, &cpnode.OpenFlareNode{
		NodeID:       "hk-2",
		OwnerUserID:  1,
		Name:         "HK Peer Edge",
		IP:           "203.0.113.11",
		ASN:          4809,
		GeoLatitude:  &latNode,
		GeoLongitude: &lonNode,
		GeoSource:    pkgnetintel.GeoSourceCity,
		Status:       "online",
	}))
	require.NoError(t, networkquality.UpsertOpenFlareNetworkQualityMatrixBatch(ctx, []*networkquality.OpenFlareNetworkQualityMatrix{
		{
			NodeID:            "hk-1",
			NodeASN:           4809,
			ClientASN:         4134,
			ClientCountry:     "CN",
			ClientRegion:      "CN-GD",
			IPFamily:          "ipv4",
			AggregationLevel:  networkquality.QualityAggregationLevelRegion,
			StatsVersion:      networkquality.StatsVersionHist64,
			TCPRTTP50Ms:       24.5,
			TCPRTTP95Ms:       34.0,
			TCPRetransRate:    0.012,
			TCPSampleCount:    20,
			TCPLastSeenAt:     &now,
			EffectiveRTTMs:    24.5,
			GeoBaseRTTMs:      1.2,
			GeoConfidence:     0.95,
			MeasurementSource: networkquality.SourceTCPPassive,
			Confidence:        0.88,
			DataSource:        networkquality.QualityMatrixDataSourceMeasured,
			LastObservedAt:    &now,
		},
		{
			NodeID:            "hk-1",
			NodeASN:           4809,
			ClientASN:         4134,
			ClientCountry:     "CN",
			ClientRegion:      "",
			IPFamily:          "ipv4",
			AggregationLevel:  networkquality.QualityAggregationLevelCountry,
			StatsVersion:      networkquality.StatsVersionHist64,
			ProbeRTTP50Ms:     29.0,
			ProbeLossRate:     0.03,
			ProbeSampleCount:  8,
			ProbeProto:        networkquality.ProbeProtoTCP,
			ProbeLastSeenAt:   &now,
			EffectiveRTTMs:    29.0,
			GeoBaseRTTMs:      5.0,
			GeoConfidence:     0.9,
			MeasurementSource: networkquality.SourceTCPActive,
			Confidence:        0.74,
			DataSource:        networkquality.QualityMatrixDataSourceMeasured,
			LastObservedAt:    &now,
		},
		{
			NodeID:            "hk-2",
			NodeASN:           4809,
			ClientASN:         99999,
			ClientCountry:     "US",
			ClientRegion:      "",
			IPFamily:          "ipv4",
			AggregationLevel:  networkquality.QualityAggregationLevelCountry,
			StatsVersion:      networkquality.StatsVersionHist64,
			TCPRTTP50Ms:       140.0,
			TCPSampleCount:    12,
			TCPLastSeenAt:     &now,
			EffectiveRTTMs:    140.0,
			GeoBaseRTTMs:      70.0,
			GeoConfidence:     0.85,
			MeasurementSource: networkquality.SourceTCPPassive,
			Confidence:        0.72,
			DataSource:        networkquality.QualityMatrixDataSourceMeasured,
			LastObservedAt:    &now,
		},
	}))

	rollupGeneration.Add(1)
	provider := NewQualityProvider()
	assert.Equal(t, QualityProviderName, provider.Name())

	qRegion := provider.EvaluateNode(ctx, "hk-1", qualityapi.ClientProfile{
		ASN:        4134,
		CountryISO: "CN",
		RegionCode: "CN-GD",
		IPFamily:   "ipv4",
		Latitude:   &latClient,
		Longitude:  &lonClient,
		GeoSource:  pkgnetintel.GeoSourceCity,
	})
	assert.Equal(t, qualityapi.SourceTierMeasuredRegion, qRegion.SourceTier)
	assert.InDelta(t, 24.5, qRegion.EffectiveRTTMs, 0.01)
	assert.InDelta(t, 34.0, qRegion.RTTP95Ms, 0.01)
	assert.InDelta(t, 0.012, qRegion.LossRate, 0.0001)
	assert.Greater(t, qRegion.QualityScore, 50.0)

	qCountry := provider.EvaluateNode(ctx, "hk-1", qualityapi.ClientProfile{
		ASN:        4134,
		CountryISO: "CN",
		RegionCode: "CN-BJ",
		IPFamily:   "ipv4",
	})
	assert.Equal(t, qualityapi.SourceTierMeasuredCountry, qCountry.SourceTier)
	assert.InDelta(t, 29.0, qCountry.EffectiveRTTMs, 0.01)
	assert.InDelta(t, 0.03, qCountry.LossRate, 0.0001)

	qInferred := provider.EvaluateNode(ctx, "hk-1", qualityapi.ClientProfile{
		ASN:        99999,
		CountryISO: "US",
		IPFamily:   "ipv4",
	})
	assert.Equal(t, qualityapi.SourceTierInferred, qInferred.SourceTier)

	qGeoPrior := provider.EvaluateNode(ctx, "hk-1", qualityapi.ClientProfile{
		ASN:        88888,
		CountryISO: "DE",
		IPFamily:   "ipv4",
	})
	assert.Equal(t, qualityapi.SourceTierGeoPrior, qGeoPrior.SourceTier)

	queries := db.DB(ctx).Callback().Query()
	matrixReads := 0
	const callback = "test:count_snapshot_matrix_reads"
	require.NoError(t, queries.Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "of_network_quality_matrix" {
			matrixReads++
		}
	}))
	snap, err := provider.ExportSnapshot(ctx, []string{"hk-1"})
	require.NoError(t, queries.Remove(callback))
	// EvaluateNode already warmed the versioned provider cache (matrix + topology), so ExportSnapshot reuses it with 0 DB reads.
	require.Equal(t, 0, matrixReads)
	require.NoError(t, err)
	assert.Equal(t, qualityapi.CompactSnapshotSchemaVersion, snap.SchemaVersion)
	assert.Equal(t, QualityProviderName, snap.ProviderName)
	require.Len(t, snap.Entries, 2)
	prior, ok := snap.NodeDefaults["hk-1"]
	require.True(t, ok)
	assert.Equal(t, uint32(4809), prior.ASN)
	// median of (24.5-1.2=23.3, 29.0-5.0=24.0) -> 23.65
	assert.InDelta(t, 23.65, prior.MedianExtra, 0.05)

	snapAgain, err := provider.ExportSnapshot(ctx, []string{"hk-1"})
	require.NoError(t, err)
	require.Same(t, snap, snapAgain)
}

func TestQualityProviderVersionedReuseAcrossMatrixTopologyNodeAndRedis(t *testing.T) {
	cleanup := setupNetQualityTestDB(t)
	defer cleanup()
	ctx := context.Background()

	lat1 := 22.3193
	lon1 := 114.1694
	lat2 := 35.6762
	lon2 := 139.6503
	now := time.Now().UTC().Truncate(time.Second)

	require.NoError(t, cpnode.CreateNode(ctx, &cpnode.OpenFlareNode{
		NodeID:       "edge-v1",
		OwnerUserID:  1,
		Name:         "Edge V1",
		IP:           "203.0.113.10",
		ASN:          13335,
		GeoLatitude:  &lat1,
		GeoLongitude: &lon1,
		GeoSource:    pkgnetintel.GeoSourceCity,
		Status:       "online",
		LastSeenAt:   &now,
	}))
	require.NoError(t, cpnode.CreateNode(ctx, &cpnode.OpenFlareNode{
		NodeID:       "edge-v2",
		OwnerUserID:  1,
		Name:         "Edge V2",
		IP:           "203.0.113.11",
		ASN:          2914,
		GeoLatitude:  &lat2,
		GeoLongitude: &lon2,
		GeoSource:    pkgnetintel.GeoSourceCity,
		Status:       "online",
		LastSeenAt:   &now,
	}))
	require.NoError(t, networkquality.UpsertOpenFlareNetworkQualityMatrixBatch(ctx, []*networkquality.OpenFlareNetworkQualityMatrix{
		{
			NodeID:            "edge-v1",
			NodeASN:           13335,
			ClientASN:         4134,
			ClientCountry:     "CN",
			IPFamily:          "ipv4",
			AggregationLevel:  networkquality.QualityAggregationLevelCountry,
			StatsVersion:      networkquality.StatsVersionHist64,
			TCPRTTP50Ms:       25.0,
			TCPSampleCount:    20,
			TCPLastSeenAt:     &now,
			EffectiveRTTMs:    25.0,
			GeoBaseRTTMs:      3.0,
			GeoConfidence:     0.95,
			MeasurementSource: networkquality.SourceTCPPassive,
			Confidence:        0.88,
			DataSource:        networkquality.QualityMatrixDataSourceMeasured,
			LastObservedAt:    &now,
		},
	}))
	require.NoError(t, networkquality.UpsertOpenFlareASTopologyEdges(ctx, []nqtypes.ObservedASEdge{
		{SrcASN: 13335, DstASN: 4134, EdgeType: "observed", HopRTTMs: 12.0, SeenAt: now},
	}))

	var matrixReads, topoReads int
	const cbName = "test:count_versioned_reads"
	queries := db.DB(ctx).Callback().Query()
	require.NoError(t, queries.Before("gorm:query").Register(cbName, func(tx *gorm.DB) {
		switch tx.Statement.Table {
		case "of_network_quality_matrix":
			matrixReads++
		case "of_as_topology_edges":
			topoReads++
		}
	}))
	t.Cleanup(func() {
		_ = queries.Remove(cbName)
	})

	provider := NewQualityProvider()

	// 1. Cold ExportSnapshot loads matrix once and AS topology once.
	snap1, err := provider.ExportSnapshot(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 1, matrixReads)
	require.Equal(t, 1, topoReads)
	require.Len(t, snap1.Entries, 1)

	// 2. Heartbeat-only change (LastSeenAt / EdgeConnections / Status): 0 matrix reads, 0 topology reads, same snapshot pointer.
	matrixReads, topoReads = 0, 0
	newSeen := now.Add(10 * time.Second)
	require.NoError(t, db.DB(ctx).Model(&fixtures.OpenFlareNode{}).
		Where("node_id = ?", "edge-v1").
		Updates(map[string]any{"last_seen_at": newSeen, "edge_connections": 420}).Error)

	snap2, err := provider.ExportSnapshot(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 0, matrixReads)
	require.Equal(t, 0, topoReads)
	require.Same(t, snap1, snap2)

	// 3. Topology-only upsert: reloads AS topology once for Predictor, 0 matrix reads, preserves CompactQualitySnapshot pointer.
	require.NoError(t, networkquality.UpsertOpenFlareASTopologyEdges(ctx, []nqtypes.ObservedASEdge{
		{SrcASN: 13335, DstASN: 4809, EdgeType: "observed", HopRTTMs: 15.0, SeenAt: now},
	}))
	matrixReads, topoReads = 0, 0
	snap3, err := provider.ExportSnapshot(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 0, matrixReads)
	require.Equal(t, 1, topoReads)
	require.Same(t, snap2, snap3)
	// Warm EvaluateNode uses cached predictor without touching DB.
	matrixReads, topoReads = 0, 0
	resWarm := provider.EvaluateNode(ctx, "edge-v1", qualityapi.ClientProfile{ASN: 4134, CountryISO: "CN", IPFamily: "ipv4"})
	require.Equal(t, qualityapi.SourceTierMeasuredCountry, resWarm.SourceTier)
	require.Equal(t, 0, matrixReads)
	require.Equal(t, 0, topoReads)

	// 4. Node Geo/ASN metadata change rebuilds priors & predictor with 0 matrix reads and 0 topology reads.
	matrixReads, topoReads = 0, 0
	require.NoError(t, db.DB(ctx).Model(&fixtures.OpenFlareNode{}).
		Where("node_id = ?", "edge-v1").
		Update("asn", 13339).Error)
	snap4, err := provider.ExportSnapshot(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 0, matrixReads)
	require.Equal(t, 0, topoReads)
	require.NotSame(t, snap3, snap4)
	require.Equal(t, uint32(13339), snap4.NodeDefaults["edge-v1"].ASN)

	// 5. Matrix mutation reloads matrix once with 0 topology reads.
	require.NoError(t, networkquality.UpsertOpenFlareNetworkQualityMatrixBatch(ctx, []*networkquality.OpenFlareNetworkQualityMatrix{
		{
			NodeID:            "edge-v1",
			NodeASN:           13339,
			ClientASN:         4134,
			ClientCountry:     "CN",
			IPFamily:          "ipv4",
			AggregationLevel:  networkquality.QualityAggregationLevelCountry,
			StatsVersion:      networkquality.StatsVersionHist64,
			TCPRTTP50Ms:       18.5,
			TCPSampleCount:    25,
			TCPLastSeenAt:     &newSeen,
			EffectiveRTTMs:    18.5,
			GeoBaseRTTMs:      3.0,
			GeoConfidence:     0.95,
			MeasurementSource: networkquality.SourceTCPPassive,
			Confidence:        0.90,
			DataSource:        networkquality.QualityMatrixDataSourceMeasured,
			LastObservedAt:    &newSeen,
		},
	}))
	matrixReads, topoReads = 0, 0
	snap5, err := provider.ExportSnapshot(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 1, matrixReads)
	require.Equal(t, 0, topoReads)
	require.NotSame(t, snap4, snap5)
	require.InDelta(t, 18.5, snap5.Entries[0].EffectiveRTTMs, 0.01)

	// 6. Multi-controller Redis synchronization: MGet + Pub/Sub invalidation from a peer controller.
	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()
	remoteRdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = remoteRdb.Close() }()

	oldRedis := db.Redis
	db.Redis = rdb
	t.Cleanup(func() {
		networkquality.ResetVersionStateForTest()
		db.Redis = oldRedis
	})

	// Seed existing peer Redis version and attach Pub/Sub listener.
	require.NoError(t, remoteRdb.Set(ctx, db.PrefixedKey("netquality:matrix_version"), "peer-init:1", time.Hour).Err())
	require.NoError(t, remoteRdb.Set(ctx, db.PrefixedKey("netquality:topology_version"), "peer-topo:1", time.Hour).Err())

	matrixReads, topoReads = 0, 0
	snapInit, err := provider.ExportSnapshot(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 1, matrixReads)
	require.Equal(t, 1, topoReads)

	// Peer updates DB row directly and broadcasts via Redis + Pub/Sub (no local BumpMatrixVersion call).
	require.NoError(t, db.DB(ctx).Model(&fixtures.OpenFlareNetworkQualityMatrix{}).
		Where("node_id = ? AND client_asn = ?", "edge-v1", 4134).
		Update("effective_rtt_ms", 12.25).Error)
	require.NoError(t, remoteRdb.Set(ctx, db.PrefixedKey("netquality:matrix_version"), "peer-ctrl:99", time.Hour).Err())
	require.NoError(t, remoteRdb.Publish(ctx, db.PrefixedKey("netquality:version_invalidation"), "peer-ctrl|matrix|peer-ctrl:99").Err())

	require.Eventually(t, func() bool {
		return networkquality.CurrentVersionTokens().Matrix == "peer-ctrl:99"
	}, 2*time.Second, 10*time.Millisecond)

	// EvaluateNode detects version change on cached provider and reloads matrix once (0 topology reads).
	matrixReads, topoReads = 0, 0
	resPeer := provider.EvaluateNode(ctx, "edge-v1", qualityapi.ClientProfile{ASN: 4134, CountryISO: "CN", IPFamily: "ipv4"})
	require.Equal(t, qualityapi.SourceTierMeasuredCountry, resPeer.SourceTier)
	snapAfterPeer, err := provider.ExportSnapshot(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 1, matrixReads)
	require.Equal(t, 0, topoReads)
	require.NotSame(t, snapInit, snapAfterPeer)
	require.Len(t, snapAfterPeer.Entries, 1)
	require.InDelta(t, 12.25, snapAfterPeer.Entries[0].EffectiveRTTMs, 0.01)

	// Repeat ExportSnapshot without remote changes -> 0 DB reads and identical pointer.
	matrixReads, topoReads = 0, 0
	snapRepeat, err := provider.ExportSnapshot(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 0, matrixReads)
	require.Equal(t, 0, topoReads)
	require.Same(t, snapAfterPeer, snapRepeat)
}
