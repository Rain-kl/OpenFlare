// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/qualityapi"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
)

func TestDNSSnapshotLoopPublishesChangesAndKeepsLastBundleOnFailure(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	var ttl atomic.Int32
	ttl.Store(60)
	manager := NewDNSSnapshotManager(func(context.Context) DNSSnapshotSettings {
		return DNSSnapshotSettings{DelegationDomain: "dns.example.test", DefaultTTL: int(ttl.Load())}
	}, func(string) string { return "" })
	stop := manager.Start(ctx, func(context.Context) time.Duration { return time.Hour })
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, stop(shutdownCtx))
	})

	initial := manager.Current()
	require.NotNil(t, initial)
	require.Equal(t, uint64(1), initial.Version())
	unchanged, err := manager.Build(ctx)
	require.NoError(t, err)
	require.Same(t, initial, unchanged)

	ttl.Store(90)
	manager.NotifyDirty()
	manager.NotifyDirty()
	require.Eventually(t, func() bool { return manager.Current().Version() == 2 }, 5*time.Second, 10*time.Millisecond)
	changed := manager.Current()
	require.Equal(t, 90, changed.Envelope.DefaultTTL)
	require.NotEqual(t, initial.ETag, changed.ETag)

	failedCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = manager.Build(failedCtx)
	require.Error(t, err)
	require.Same(t, changed, manager.Current())
}

type staticPointerQualityProvider struct {
	current atomic.Pointer[qualityapi.CompactQualitySnapshot]
}

func (s *staticPointerQualityProvider) Name() string { return "test_static" }

func (s *staticPointerQualityProvider) Generation() uint64 {
	if snap := s.current.Load(); snap != nil {
		return snap.Generation
	}
	return 0
}

func (s *staticPointerQualityProvider) EvaluateNode(_ context.Context, nodeID string, _ qualityapi.ClientProfile) qualityapi.NodeLinkQuality {
	return qualityapi.DefaultFallbackQuality(nodeID)
}

func (s *staticPointerQualityProvider) EvaluateNodes(_ context.Context, nodeIDs []string, _ qualityapi.ClientProfile) map[string]qualityapi.NodeLinkQuality {
	return (qualityapi.FallbackProvider{}).EvaluateNodes(context.Background(), nodeIDs, qualityapi.ClientProfile{})
}

func (s *staticPointerQualityProvider) ExportSnapshot(_ context.Context, _ []string) (*qualityapi.CompactQualitySnapshot, error) {
	return s.current.Load(), nil
}

func TestDNSSnapshotReusesSerializedQualityBytesIdentically(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := t.Context()

	snap1 := &qualityapi.CompactQualitySnapshot{
		SchemaVersion: qualityapi.CompactSnapshotSchemaVersion,
		Generation:    7,
		GeneratedAt:   time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
		ProviderName:  "test_static",
		Entries: []qualityapi.CompactQualityEntry{
			{
				NodeID:          "edge-1",
				ClientASN:       4134,
				ClientCountry:   "CN",
				IPFamily:        "ipv4",
				Level:           "country",
				EffectiveRTTMs:  28.5,
				ObservedRTTMs:   28.5,
				PredictedRTTMs:  24.0,
				RTTP95Ms:        36.0,
				P95Weight:       0.15,
				Confidence:      0.91,
				QualityState:    qualityapi.QualityStateHealthy,
				ExplorePriority: 0.0,
				GeoBaseRTTMs:    18.0,
				GeoBaseKnown:    true,
				SourceTier:      qualityapi.SourceTierMeasuredCountry,
			},
		},
		NodeDefaults: map[string]qualityapi.CompactNodePrior{
			"edge-1": {ASN: 13335, MedianExtra: 10.5},
		},
	}

	provider := &staticPointerQualityProvider{}
	provider.current.Store(snap1)
	qualityapi.RegisterDefault(provider)
	t.Cleanup(func() {
		qualityapi.RegisterDefault(nil)
	})

	var ttl atomic.Int32
	ttl.Store(60)
	manager := NewDNSSnapshotManager(func(context.Context) DNSSnapshotSettings {
		return DNSSnapshotSettings{
			DelegationDomain: "dns.example.test",
			NSHosts:          []string{"ns1.example.test"},
			DefaultTTL:       int(ttl.Load()),
		}
	}, func(string) string { return "" })

	b1, err := manager.Build(ctx)
	require.NoError(t, err)
	expectedJSON1, err := json.Marshal(&b1.Envelope)
	require.NoError(t, err)
	require.Equal(t, expectedJSON1, b1.JSONBytes)
	require.Same(t, snap1, manager.lastQualityPtr)

	// Mutate TTL so the envelope version increments while Quality snapshot pointer stays identical.
	ttl.Store(120)
	b2, err := manager.Build(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(2), b2.Version())
	require.Same(t, snap1, manager.lastQualityPtr)
	expectedJSON2, err := json.Marshal(&b2.Envelope)
	require.NoError(t, err)
	require.Equal(t, expectedJSON2, b2.JSONBytes)

	// Recompute ETag independently via json.Marshal of a zero-timestamp quality copy to verify exact byte equivalence.
	qc := *snap1
	qc.GeneratedAt = time.Time{}
	qHashRaw, err := json.Marshal(&qc)
	require.NoError(t, err)
	wantETag, err := computeSnapshotContentETag(&b2.Envelope, qHashRaw)
	require.NoError(t, err)
	require.Equal(t, wantETag, b2.ETag)

	// Swap to a new CompactQualitySnapshot pointer and confirm serialized bytes update accurately.
	snap2 := &qualityapi.CompactQualitySnapshot{
		SchemaVersion: qualityapi.CompactSnapshotSchemaVersion,
		Generation:    8,
		GeneratedAt:   time.Date(2026, 12, 14, 10, 5, 0, 0, time.UTC),
		ProviderName:  "test_static",
		Entries: []qualityapi.CompactQualityEntry{
			{
				NodeID:         "edge-1",
				ClientASN:      4809,
				ClientCountry:  "CN",
				IPFamily:       "ipv4",
				Level:          "country",
				EffectiveRTTMs: 19.25,
				QualityState:   qualityapi.QualityStateHealthy,
				SourceTier:     qualityapi.SourceTierMeasuredCountry,
			},
		},
		NodeDefaults: map[string]qualityapi.CompactNodePrior{},
	}
	provider.current.Store(snap2)

	b3, err := manager.Build(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(3), b3.Version())
	require.Same(t, snap2, manager.lastQualityPtr)
	expectedJSON3, err := json.Marshal(&b3.Envelope)
	require.NoError(t, err)
	require.Equal(t, expectedJSON3, b3.JSONBytes)
	require.NotEqual(t, b2.ETag, b3.ETag)
}
