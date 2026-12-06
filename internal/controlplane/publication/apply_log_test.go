// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
)

func TestRepeatedLegacyApplySuccessRefreshesNode(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)
	node := fixtures.OpenFlareNode{
		NodeID: "legacy-apply", Name: "Legacy Edge", AccessToken: "legacy-apply-fixture", Engine: "openresty",
	}
	require.NoError(t, conn.Create(&node).Error)
	payload := protocol.ApplyLogPayload{NodeID: node.NodeID, Engine: node.Engine, Version: "v1", Result: "success", Checksum: "digest"}

	first, err := RecordApplyLog(ctx, payload, now)
	require.NoError(t, err)
	repeatedAt := now.Add(time.Second)
	repeated, err := RecordApplyLog(ctx, payload, repeatedAt)
	require.NoError(t, err)
	require.Equal(t, first.ID, repeated.ID)
	_, count, err := ListApplyLogs(ctx, node.NodeID, 1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)

	require.NoError(t, conn.Where("node_id = ?", node.NodeID).Take(&node).Error)
	require.Equal(t, "v1", node.CurrentVersion)
	require.WithinDuration(t, repeatedAt, *node.LastSeenAt, time.Millisecond)
}
