// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestNodeReportReplacesCommittedStatus(t *testing.T) {
	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	db.SetDB(sqliteDB)
	t.Cleanup(func() { db.SetDB(nil) })
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&model.OpenFlareNode{}))
	now := time.Now()
	expiredAt := now.Add(-2 * model.OpenFlareNodeHeartbeatTimeout)
	before := model.OpenFlareNode{
		NodeID: "race-edge", Name: "Edge", AccessToken: "race-edge-token",
		Engine: "pingora", Status: "online", OpenrestyStatus: "healthy", LastSeenAt: &expiredAt,
	}
	require.NoError(t, db.DB(ctx).Create(&before).Error)

	expired, err := MarkExpiredOffline(ctx, now)
	require.NoError(t, err)
	require.Len(t, expired, 1)
	require.Equal(t, before.NodeID, expired[0].NodeID)
	expired, err = MarkExpiredOffline(ctx, now)
	require.NoError(t, err)
	require.Empty(t, expired)

	report := before
	report.OpenrestyStatus = "unhealthy"
	replaced, err := SaveRuntime(ctx, before.ID, before.AccessToken, before.Engine, before.Status, before.OpenrestyStatus, before.LastSeenAt, map[string]any{"last_seen_at": now, "status": report.Status, "openresty_status": report.OpenrestyStatus})
	require.NoError(t, err)
	assert.Equal(t, "offline", replaced.Status)
	assert.Equal(t, "healthy", replaced.OpenrestyStatus)

	replaced, err = SaveRuntime(ctx, before.ID, before.AccessToken, before.Engine, before.Status, before.OpenrestyStatus, before.LastSeenAt, map[string]any{"last_seen_at": now, "status": report.Status, "openresty_status": report.OpenrestyStatus})
	require.NoError(t, err)
	assert.Equal(t, "online", replaced.Status)
	assert.Equal(t, "unhealthy", replaced.OpenrestyStatus)
}
