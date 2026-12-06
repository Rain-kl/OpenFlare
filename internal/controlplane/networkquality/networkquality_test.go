// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package networkquality

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
)

func TestProbeTargetLifecycleAndBackoff(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := context.Background()

	target := &OpenFlareProbeTarget{
		Name:          "Test Anchor",
		IP:            "203.0.113.10",
		IPFamily:      "ipv4",
		ProbeProto:    ProbeProtoTCP,
		Port:          443,
		ASN:           64512,
		Country:       "US",
		TargetType:    ProbeTargetTypeManual,
		AnycastStatus: "confirmed",
		Enabled:       true,
	}
	require.NoError(t, CreateOpenFlareProbeTarget(ctx, target))
	require.NotZero(t, target.ID)

	got, err := GetOpenFlareProbeTargetByEndpoint(ctx, "203.0.113.10", ProbeProtoTCP, 443)
	require.NoError(t, err)
	require.Equal(t, target.ID, got.ID)

	now := time.Now().UTC()
	require.NoError(t, RecordOpenFlareProbeTargetOutcome(
		ctx, target.ID, "edge-1", "203.0.113.10", ProbeProtoTCP, 443,
		false, 0, "timeout", now, time.Minute, 10*time.Minute,
	))
	states, err := ListOpenFlareProbeTargetStates(ctx, "edge-1", []uint{target.ID})
	require.NoError(t, err)
	require.Len(t, states, 1)
	require.Equal(t, 1, states[0].ConsecutiveFailures)

	require.NoError(t, RecordOpenFlareProbeTargetOutcome(
		ctx, target.ID, "edge-1", "203.0.113.10", ProbeProtoTCP, 443,
		true, 12.5, "", now.Add(time.Minute), time.Minute, 10*time.Minute,
	))
	states, err = ListOpenFlareProbeTargetStates(ctx, "edge-1", []uint{target.ID})
	require.NoError(t, err)
	require.Len(t, states, 1)
	require.Equal(t, 0, states[0].ConsecutiveFailures)

	require.NoError(t, DeleteOpenFlareProbeTarget(ctx, target.ID))
	_, err = GetOpenFlareProbeTargetByID(ctx, target.ID)
	require.Error(t, err)
	enabled, err := ListEnabledOpenFlareProbeTargets(ctx)
	require.NoError(t, err)
	for _, item := range enabled {
		require.NotEqual(t, target.ID, item.ID)
	}
}
