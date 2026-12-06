// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// accessLogTestDBSeq ensures each test receives an isolated in-memory sqlite DB.
var accessLogTestDBSeq int64

func setupAccessLogTestEnvironment(t *testing.T) (context.Context, func()) {
	t.Helper()
	dsn := fmt.Sprintf("file:cp-access-log-test-%d?mode=memory&cache=shared", atomic.AddInt64(&accessLogTestDBSeq, 1))
	gdb, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
		Logger:                                   logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	require.NoError(t, gdb.AutoMigrate(&analyticsmodel.NodeAccessLog{}))
	db.SetDB(gdb)

	logstore.ResetForTest()
	logstore.SetConfigReader(func(_ context.Context, key string) (string, error) {
		if key == model.ConfigKeyLogDatabase {
			return "sqlite", nil
		}
		return "", nil
	})
	logstore.SetAccessLogHooks(logstore.AccessLogHooks{})
	logstore.SetObservabilityHooks(logstore.ObservabilityHooks{})

	ctx := context.Background()
	store, err := logstore.Active(ctx)
	require.NoError(t, err)
	logstore.SetAccessLogHooks(logstore.AccessLogHooks{
		QueueNodeAccessLogs: func(logs []analyticsmodel.NodeAccessLog) {
			require.NoError(t, store.AccessLogs.BatchInsertNodeAccessLogs(context.Background(), logs))
		},
	})
	return ctx, func() {
		logstore.SetAccessLogHooks(logstore.AccessLogHooks{})
		logstore.ResetForTest()
		db.SetDB(nil)
	}
}

func seedAccessLogs(t *testing.T, ctx context.Context, now time.Time) {
	t.Helper()
	records := []*model.OpenFlareAccessLog{
		{NodeID: "node-a", LoggedAt: now.Add(-5 * time.Minute), RemoteAddr: "1.1.1.1", Region: "US", Host: "a.example.com", Path: "/alpha", StatusCode: 200},
		{NodeID: "node-a", LoggedAt: now.Add(-4 * time.Minute), RemoteAddr: "2.2.2.2", Region: "US", Host: "a.example.com", Path: "/beta", StatusCode: 404},
		{NodeID: "node-b", LoggedAt: now.Add(-3 * time.Minute), RemoteAddr: "1.1.1.1", Region: "EU", Host: "b.example.com", Path: "/gamma", StatusCode: 502},
		{NodeID: "node-b", LoggedAt: now.Add(-2 * time.Minute), RemoteAddr: "3.3.3.3", Region: "EU", Host: "b.example.com", Path: "/delta", StatusCode: 200},
		{NodeID: "node-b", LoggedAt: now.Add(-1 * time.Minute), RemoteAddr: "", Region: "", Host: "b.example.com", Path: "/empty-ip", StatusCode: 200},
	}
	require.NoError(t, InsertAccessLogsBatch(ctx, records))
}

func TestListAccessLogsPaginated(t *testing.T) {
	ctx, cleanup := setupAccessLogTestEnvironment(t)
	defer cleanup()

	now := time.Now().UTC()
	for index := range 15 {
		record := &model.OpenFlareAccessLog{
			NodeID:     "node-page",
			LoggedAt:   now.Add(-time.Duration(index) * time.Minute),
			RemoteAddr: fmt.Sprintf("203.0.113.%d", (index%5)+1),
			Host:       "example.com",
			Path:       fmt.Sprintf("/path-%02d", index),
			StatusCode: 200,
		}
		require.NoError(t, InsertAccessLogsBatch(ctx, []*model.OpenFlareAccessLog{record}))
	}

	query := model.OpenFlareAccessLogQuery{
		NodeID:    "node-page",
		Since:     now.Add(-24 * time.Hour),
		Page:      1,
		PageSize:  5,
		SortBy:    "logged_at",
		SortOrder: "desc",
	}
	page, err := ListAccessLogs(ctx, query)
	require.NoError(t, err)
	require.Len(t, page, 5)
	assert.Equal(t, "/path-05", page[0].Path)
	assert.Equal(t, "/path-09", page[4].Path)
}

func TestCountAccessLogs(t *testing.T) {
	ctx, cleanup := setupAccessLogTestEnvironment(t)
	defer cleanup()

	now := time.Now().UTC()
	seedAccessLogs(t, ctx, now)

	query := model.OpenFlareAccessLogQuery{
		Since: now.Add(-10 * time.Minute),
	}
	totalRecords, totalIPs, _, err := CountAccessLogs(ctx, query)
	require.NoError(t, err)
	assert.Equal(t, int64(5), totalRecords)
	assert.Equal(t, int64(3), totalIPs)
}

func TestListAccessLogsFiltersAndSort(t *testing.T) {
	ctx, cleanup := setupAccessLogTestEnvironment(t)
	defer cleanup()

	now := time.Now().UTC()
	seedAccessLogs(t, ctx, now)

	query := model.OpenFlareAccessLogQuery{
		NodeID:    "node-a",
		Since:     now.Add(-10 * time.Minute),
		SortBy:    "status_code",
		SortOrder: "desc",
	}
	rows, err := ListAccessLogs(ctx, query)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, 404, rows[0].StatusCode)
	assert.Equal(t, 200, rows[1].StatusCode)
}

func TestDeleteAccessLogsBefore(t *testing.T) {
	ctx, cleanup := setupAccessLogTestEnvironment(t)
	defer cleanup()

	now := time.Now().UTC()
	seedAccessLogs(t, ctx, now)

	deleted, err := DeleteAccessLogsBefore(ctx, now.Add(-2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, int64(3), deleted)

	totalRecords, _, _, err := CountAccessLogs(ctx, model.OpenFlareAccessLogQuery{Since: now.Add(-10 * time.Minute)})
	require.NoError(t, err)
	assert.Equal(t, int64(2), totalRecords)
}
