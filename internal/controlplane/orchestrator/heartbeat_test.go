// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package orchestrator

import (
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestHeartbeatFactsPreserveOmittedHealthAndRollbackOnFailure(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		const nodeID = "profile-edge"
		now := time.Now().UTC()
		reported := []protocol.NodeHealthEvent{{EventType: "CPU Load", Severity: " CRITICAL ", Message: " overloaded "}}
		require.NoError(t, PersistHeartbeatFacts(ctx, nodeID, &protocol.NodeSystemProfile{OSName: " First OS "}, reported, now))
		profile, err := node.GetSystemProfile(ctx, nodeID)
		require.NoError(t, err)
		require.Equal(t, "First OS", profile.OSName)
		var event model.OpenFlareHealthEvent
		require.NoError(t, conn.Where("node_id = ?", nodeID).First(&event).Error)
		require.Equal(t, "cpu_load", event.EventType)
		require.Equal(t, "critical", event.Severity)
		require.Equal(t, now.Unix(), event.FirstTriggeredAt.Unix())

		require.NoError(t, PersistHeartbeatFacts(ctx, nodeID, &protocol.NodeSystemProfile{OSName: "Second OS"}, nil, now))
		require.NoError(t, conn.First(&event, event.ID).Error)
		require.Equal(t, "active", event.Status)
		require.NoError(t, PersistHeartbeatFacts(ctx, nodeID, nil, []protocol.NodeHealthEvent{}, now))
		require.NoError(t, conn.First(&event, event.ID).Error)
		require.Equal(t, "resolved", event.Status)

		require.NoError(t, conn.Migrator().DropTable(&model.OpenFlareHealthEvent{}))
		err = PersistHeartbeatFacts(ctx, nodeID, &protocol.NodeSystemProfile{OSName: "rolled back"}, reported, now)
		require.Error(t, err)
		profile, err = node.GetSystemProfile(ctx, nodeID)
		require.NoError(t, err)
		require.Equal(t, "Second OS", profile.OSName)
	})
}
