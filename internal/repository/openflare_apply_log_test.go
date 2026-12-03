// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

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

func setupApplyLogModelTestDB(t *testing.T) func() {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(&model.OpenFlareApplyLog{}))

	db.SetDB(sqliteDB)
	return func() {
		db.SetDB(nil)
	}
}

func TestIsRepeatSuccessApplyLog(t *testing.T) {
	latest := &model.OpenFlareApplyLog{
		Version:  "20260615-001",
		Checksum: "checksum-a",
		Result:   "success",
	}

	assert.True(t, model.IsRepeatSuccessApplyLog(latest, "20260615-001", "checksum-a", "success"))
	assert.False(t, model.IsRepeatSuccessApplyLog(latest, "20260615-002", "checksum-a", "success"))
	assert.False(t, model.IsRepeatSuccessApplyLog(latest, "20260615-001", "checksum-b", "success"))
	assert.False(t, model.IsRepeatSuccessApplyLog(latest, "20260615-001", "checksum-a", "failed"))
	assert.False(t, model.IsRepeatSuccessApplyLog(nil, "20260615-001", "checksum-a", "success"))
}

func TestGetLatestOpenFlareApplyLogByNodeID(t *testing.T) {
	cleanup := setupApplyLogModelTestDB(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now().UTC()
	require.NoError(t, db.DB(ctx).Create(&model.OpenFlareApplyLog{
		NodeID:    "node-1",
		Version:   "v1",
		Result:    "success",
		Checksum:  "checksum-1",
		CreatedAt: now.Add(-time.Hour),
	}).Error)
	require.NoError(t, db.DB(ctx).Create(&model.OpenFlareApplyLog{
		NodeID:    "node-1",
		Version:   "v2",
		Result:    "success",
		Checksum:  "checksum-2",
		CreatedAt: now,
	}).Error)

	latest, err := GetLatestOpenFlareApplyLogByNodeID(ctx, "node-1")
	require.NoError(t, err)
	require.NotNil(t, latest)
	assert.Equal(t, "v2", latest.Version)

	missing, err := GetLatestOpenFlareApplyLogByNodeID(ctx, "node-missing")
	require.NoError(t, err)
	assert.Nil(t, missing)
}

func TestNodeReportReplacesCommittedStatus(t *testing.T) {
	t.Cleanup(setupApplyLogModelTestDB(t))
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&model.OpenFlareNode{}))
	now := time.Now()
	expiredAt := now.Add(-2 * model.OpenFlareNodeHeartbeatTimeout)
	before := model.OpenFlareNode{
		NodeID: "race-edge", Name: "Edge", AccessToken: "race-edge-token",
		Engine: "pingora", Status: "online", OpenrestyStatus: "healthy", LastSeenAt: &expiredAt,
	}
	require.NoError(t, CreateOpenFlareNode(ctx, &before))

	expired, err := MarkExpiredOpenFlareNodesOffline(ctx, now)
	require.NoError(t, err)
	require.Len(t, expired, 1)
	require.Equal(t, before.NodeID, expired[0].NodeID)
	expired, err = MarkExpiredOpenFlareNodesOffline(ctx, now)
	require.NoError(t, err)
	require.Empty(t, expired)

	report := before
	report.OpenrestyStatus = "unhealthy"
	replaced, err := UpdateOpenFlareNodeRuntime(ctx, &report, &before, map[string]any{"last_seen_at": now})
	require.NoError(t, err)
	assert.Equal(t, "offline", replaced.Status)
	assert.Equal(t, "healthy", replaced.OpenrestyStatus)

	replaced, err = UpdateOpenFlareNodeRuntime(ctx, &report, &before, map[string]any{"last_seen_at": now})
	require.NoError(t, err)
	assert.Equal(t, "online", replaced.Status)
	assert.Equal(t, "unhealthy", replaced.OpenrestyStatus)
}
