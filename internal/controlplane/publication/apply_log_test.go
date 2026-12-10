// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
)

func TestRecordApplyLogUpdatesSummaryOnlyForActiveRelease(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)
	node := fixtures.OpenFlareNode{
		NodeID: "edge-apply", Name: "Edge", AccessToken: "edge-apply-fixture", Engine: "pingora",
	}
	require.NoError(t, conn.Create(&node).Error)
	require.NoError(t, conn.Create(&fixtures.ConfigVersion{
		Version: "edge-live-r2", Engine: "pingora", ReleaseSequence: 2, IsActive: true, PayloadChecksum: "digest-r2",
	}).Error)

	stalePayload := protocol.ApplyLogPayload{
		NodeID: node.NodeID, Engine: "pingora", Version: "edge-live-r1", Result: "success",
		ReleaseSequence: 1, PayloadChecksum: "digest-r1",
	}
	if _, err := RecordApplyLog(ctx, stalePayload, now); err != nil {
		t.Fatalf("RecordApplyLog(stale) error = %v", err)
	}
	require.NoError(t, conn.Where("node_id = ?", node.NodeID).Take(&node).Error)
	require.Empty(t, node.CurrentVersion)

	activePayload := protocol.ApplyLogPayload{
		NodeID: node.NodeID, Engine: "pingora", Version: "edge-live-r2", Result: "success",
		ReleaseSequence: 2, PayloadChecksum: "digest-r2",
	}
	appliedAt := now.Add(time.Second)
	if _, err := RecordApplyLog(ctx, activePayload, appliedAt); err != nil {
		t.Fatalf("RecordApplyLog(active) error = %v", err)
	}
	_, count, err := ListApplyLogs(ctx, node.NodeID, 1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, count)

	require.NoError(t, conn.Where("node_id = ?", node.NodeID).Take(&node).Error)
	require.Equal(t, "edge-live-r2", node.CurrentVersion)
	require.WithinDuration(t, appliedAt, *node.LastSeenAt, time.Millisecond)

	// Guard against unused import when db is only needed via testdb.
	_ = db.DB(ctx)
}
