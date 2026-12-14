// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"slices"
	"strconv"
	"testing"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestConfigManifestSharesSiteMetadataAndPullRereadsIt locks both halves of the
// release identity contract: one manifest describes one release, while a pull
// that arrives later must resolve whatever is current at that moment.
func TestConfigManifestSharesSiteMetadataAndPullRereadsIt(t *testing.T) {
	t.Cleanup(setupWAFIPGroupTestDB(t))
	ctx := t.Context()

	group := &cpsecurity.WAFIPGroup{Name: "manifest share", Type: "manual", Enabled: true, IPList: `["192.0.2.90"]`}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, group))
	seedActiveConfigWithWAFGraphIPGroup(t, ctx, group.ID)

	// Both providers below resolve the site release identity independently.
	previous := configProviders
	configProviders = []configProvider{
		{key: snapshotKey, describe: describeSiteSnapshot},
		{key: ipGroupPrefix, prefix: true, describe: describeIPGroups},
	}
	t.Cleanup(func() { configProviders = previous })

	metadataReads := 0
	const callback = "test:count_site_metadata"
	queries := db.DB(ctx).Callback().Query()
	require.NoError(t, queries.Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == (&fixtures.ConfigVersion{}).TableName() &&
			slices.Contains(tx.Statement.Selects, "payload_checksum") {
			metadataReads++
		}
	}))
	t.Cleanup(func() { _ = queries.Remove(callback) })

	node := &cpnode.OpenFlareNode{NodeID: "edge-manifest", NodeType: nodeTypeEdge, Engine: enginePingora, OwnerUserID: 42}
	manifest := configManifest(ctx, node, "")
	require.Equal(t, 1, metadataReads, "site and WAF providers must share one release identity")
	require.Contains(t, manifest.Resources, snapshotKey)

	key := ipGroupPrefix + strconv.FormatUint(uint64(group.ID), 10)
	digest := manifest.Resources[key].SHA256
	require.NotEmpty(t, digest)
	body, err := pullConfigResource(ctx, node, key, digest)
	require.NoError(t, err)
	require.Contains(t, string(body), "192.0.2.90")
	require.Equal(t, 2, metadataReads, "an independent pull must resolve the current release identity")
}
