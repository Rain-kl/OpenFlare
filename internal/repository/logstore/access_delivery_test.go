// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"context"
	"strings"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func deliveryFixture(node string) (logstore.AccessDelivery, []m.NodeAccessLog) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	d := logstore.AccessDelivery{NodeID: node, BatchID: strings.Repeat("a", 32), Digest: strings.Repeat("b", 64), IssuedAt: now.Unix(), ItemCount: 2}
	rows := []m.NodeAccessLog{{NodeID: node, Host: "test.example", Path: "/one", LoggedAt: now, StatusCode: 200, RequestID: strings.Repeat("1", 32)},
		{NodeID: node, Host: "test.example", Path: "/two", LoggedAt: now, StatusCode: 200, RequestID: strings.Repeat("2", 32)}}
	return d, rows
}

func checkDeliveryReplay(t *testing.T, target, node string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, target))
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
	st, err := logstore.BuildForMigration(ctx, target)
	require.NoError(t, err)
	d, rows := deliveryFixture(node)
	now := rows[0].LoggedAt
	require.NoError(t, st.AccessLogs.EnsurePartitions(ctx, now, now))
	committed, err := logstore.AccessDeliveryCommitted(ctx, d)
	require.NoError(t, err)
	require.False(t, committed)
	require.NoError(t, logstore.BeginMigration(ctx))
	require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrMigrating)
	require.NoError(t, logstore.FinishMigration(ctx, ""))
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	// Lose the ACK. A new queue admission may have different generated row IDs.
	rows[0].ID, rows[1].ID = 0, 0
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	committed, err = logstore.AccessDeliveryCommitted(ctx, d)
	require.NoError(t, err)
	require.True(t, committed)
	other := d
	other.Digest = strings.Repeat("c", 64)
	require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, other, rows), logstore.ErrDeliveryConflict)
	_, err = logstore.AccessDeliveryCommitted(ctx, other)
	require.ErrorIs(t, err, logstore.ErrDeliveryConflict)
	total, _, _, err := st.AccessLogs.Count(ctx, model.OpenFlareAccessLogQuery{NodeID: d.NodeID})
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	hours, err := st.Observability.ListAccessLogHourly(ctx, d.NodeID, now.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, hours, 1)
	require.EqualValues(t, 2, hours[0].RequestCount)
	require.NoError(t, logstore.BeginMigration(ctx))
	require.NoError(t, logstore.FinishMigration(ctx, ""))
}

func TestAccessDelivery(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		checkDeliveryReplay(t, dialect, "test-relational")
		d, rows := deliveryFixture("other-node")
		// A failed second row must also roll back the receipt and first row.
		rows[1].ClientIPSource = "invalid"
		require.Error(t, logstore.CommitAccessDelivery(ctx, d, rows))
		committed, err := logstore.AccessDeliveryCommitted(ctx, d)
		require.NoError(t, err)
		require.False(t, committed)
		var n int64
		require.NoError(t, conn.Model(&m.NodeAccessLog{}).Where("node_id=?", d.NodeID).Count(&n).Error)
		require.Zero(t, n)
		rows[1].ClientIPSource = ""
		require.Error(t, db.WithinTx(ctx, func(inner context.Context) error { return logstore.CommitAccessDelivery(inner, d, rows) }))
		results := make(chan error, 4)
		for range cap(results) {
			go func() { results <- logstore.CommitAccessDelivery(ctx, d, append([]m.NodeAccessLog(nil), rows...)) }()
		}
		for range cap(results) {
			require.NoError(t, <-results)
		}
		require.NoError(t, conn.Model(&m.NodeAccessLog{}).Where("node_id=?", d.NodeID).Count(&n).Error)
		require.EqualValues(t, 2, n)
		d.IssuedAt -= 9 * 24 * 3600
		require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
		d.BatchID = strings.Repeat("f", 32)
		require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrDeliveryExpired)
		_, err = logstore.AccessDeliveryCommitted(ctx, d)
		require.ErrorIs(t, err, logstore.ErrDeliveryExpired)
	})
}
