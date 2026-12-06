// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQuarantineAndReinstateUseCurrentCredential(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		now := time.Now().UTC()
		original := fixtures.OpenFlareNode{
			NodeID: "security-fixture", Name: "Fixture", AccessToken: "old-node-token", Status: "online",
			LastSeenAt: &now, ComputeCapacityAt: &now, ComputeCapacityJSON: `{"processes":1}`,
		}
		require.NoError(t, conn.Create(&original).Error)
		match := CredentialMatch{ID: original.ID, NodeID: original.NodeID, AccessToken: original.AccessToken}

		quarantined, err := Quarantine(ctx, match, " "+strings.Repeat("隔", 260)+" ")
		require.NoError(t, err)
		require.NotEqual(t, original.AccessToken, quarantined.AccessToken)
		require.Equal(t, strings.Repeat("隔", 255), quarantined.Reason)
		_, err = Reinstate(ctx, match)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)

		var stored fixtures.OpenFlareNode
		require.NoError(t, conn.First(&stored, original.ID).Error)
		require.True(t, stored.IsQuarantined())
		require.Equal(t, quarantined.AccessToken, stored.AccessToken)
		require.NotNil(t, stored.ComputeCapacityAt)

		match.AccessToken = quarantined.AccessToken
		reinstated, err := Reinstate(ctx, match)
		require.NoError(t, err)
		stored = fixtures.OpenFlareNode{}
		require.NoError(t, conn.First(&stored, original.ID).Error)
		require.False(t, stored.IsQuarantined())
		require.Equal(t, "pending", stored.Status)
		require.Equal(t, reinstated.AccessToken, stored.AccessToken)
		require.NotEqual(t, quarantined.AccessToken, stored.AccessToken)
		require.Nil(t, stored.LastSeenAt)
		require.Nil(t, stored.ComputeCapacityAt)
		require.Empty(t, stored.ComputeCapacityJSON)
	})
}
