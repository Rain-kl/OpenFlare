// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"fmt"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication/internal/store"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/stretchr/testify/require"
)

// TestPublishedWAFIPGroupIDsResolvesSuppliedReleaseIdentity proves the WAF group
// references come from the release the caller describes, not from whichever
// release happens to be active, so Site, Pages and WAF describe the same release.
func TestPublishedWAFIPGroupIDsResolvesSuppliedReleaseIdentity(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()
	resetPublishedSiteScope(t)

	active := &cpsecurity.WAFIPGroup{Name: "active release group", Type: "manual", Enabled: true, IPList: `["192.0.2.11"]`}
	next := &cpsecurity.WAFIPGroup{Name: "next release group", Type: "manual", Enabled: true, IPList: `["192.0.2.12"]`}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, active))
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, next))

	activeMeta := createReleaseReferencingIPGroup(t, ctx, "identity-v1", 1, true, active.ID)
	nextMeta := createReleaseReferencingIPGroup(t, ctx, "identity-v2", 2, false, next.ID)

	ids, err := PublishedWAFIPGroupIDs(ctx, &nextMeta)
	require.NoError(t, err)
	require.Equal(t, []uint{next.ID}, ids)

	ids, err = PublishedWAFIPGroupIDs(ctx, &activeMeta)
	require.NoError(t, err)
	require.Equal(t, []uint{active.ID}, ids)

	stale := nextMeta
	stale.PayloadChecksum = "stale-payload-checksum"
	_, err = PublishedWAFIPGroupIDs(ctx, &stale)
	require.ErrorIs(t, err, ErrSiteReleaseChanged)
}

func resetPublishedSiteScope(t *testing.T) {
	t.Helper()
	reset := func() {
		publishedSites.Lock()
		publishedSites.current = nil
		publishedSites.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

func createReleaseReferencingIPGroup(
	t *testing.T,
	ctx context.Context,
	version string,
	sequence int64,
	active bool,
	ipGroupID uint,
) protocol.ActiveConfigMeta {
	t.Helper()
	snapshot := fmt.Sprintf(
		`{"routes":[],"waf":{"rule_groups":[{"id":1,"name":%q,"enabled":true,`+
			`"graph":{"entry":"match","nodes":{"match":{"type":"ip_match","config":{"ip_group_ids":[%d]}}}}}],"bindings":[]}}`,
		version, ipGroupID,
	)
	checksum := "checksum-" + version
	require.NoError(t, db.DB(ctx).Create(&store.ConfigVersionRow{
		Version: version, SnapshotJSON: snapshot, SupportFilesJSON: "[]",
		Checksum: checksum, PayloadChecksum: checksum, IsActive: active,
		Engine: "pingora", ReleaseSequence: sequence, CreatedBy: "release-test",
	}).Error)
	return protocol.ActiveConfigMeta{
		Version: version, Checksum: checksum, Engine: "pingora",
		ReleaseSequence: sequence, PayloadChecksum: checksum,
	}
}
