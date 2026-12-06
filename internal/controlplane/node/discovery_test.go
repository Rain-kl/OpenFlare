// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"errors"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDiscoveredEdgeEnrollmentReservesPortOnlyOnFirstWrite(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		input := DiscoveredEdge{
			OwnerUserID: 5, NodeID: "discovered-edge", AccessToken: "first-token", Retryable: true,
			Runtime: RuntimeState{Name: "initial", Engine: EnginePingora, Status: "online", CapabilitiesJSON: "[]"},
		}
		var assignedID uint
		checker := func(_ context.Context, ownerID uint64, nodeID string, id uint, port uint16) (bool, error) {
			require.Equal(t, input.OwnerUserID, ownerID)
			require.Equal(t, input.NodeID, nodeID)
			require.Equal(t, DefaultTunnelIngressPort, port)
			assignedID = id
			return true, nil
		}
		created, err := RegisterDiscoveredEdge(ctx, input, checker)
		require.NoError(t, err)
		require.True(t, created)
		require.NotZero(t, assignedID)

		input.Runtime.Name = "retry"
		created, err = RegisterDiscoveredEdge(ctx, input, func(context.Context, uint64, string, uint, uint16) (bool, error) {
			return false, errors.New("retry should not allocate another port")
		})
		require.NoError(t, err)
		require.False(t, created)
		var row fixtures.OpenFlareNode
		require.NoError(t, conn.First(&row, assignedID).Error)
		require.Equal(t, "initial", row.Name)
		require.Equal(t, DefaultTunnelIngressPort, row.TunnelIngressPort)

		input.NodeID = "rollback-edge"
		failure := errors.New("port inventory unavailable")
		created, err = RegisterDiscoveredEdge(ctx, input, func(context.Context, uint64, string, uint, uint16) (bool, error) {
			return false, failure
		})
		require.ErrorIs(t, err, failure)
		require.False(t, created)
		require.ErrorIs(t, conn.Where("node_id = ?", input.NodeID).First(&fixtures.OpenFlareNode{}).Error, gorm.ErrRecordNotFound)
	})
}
