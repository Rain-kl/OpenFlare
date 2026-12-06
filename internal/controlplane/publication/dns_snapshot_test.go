// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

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
