// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRequestDetails(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		store, err := logstore.BuildForMigration(t.Context(), dialect)
		require.NoError(t, err)
		exerciseDetails(t, store.AccessLogs, func(d m.RequestDetail) {
			require.NoError(t, conn.Create(&d).Error)
		})
	})
}

func TestSQLiteRequestIDLookupUsesIndex(t *testing.T) {
	db := testdb.OpenMigratedSQLite(t)
	store, err := logstore.BuildForMigration(t.Context(), "sqlite")
	require.NoError(t, err)

	// Explain the actual lookup with its bound parameters, not interpolated SQL.
	var query string
	var args []any
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:request-id", func(tx *gorm.DB) {
		if tx.Statement.Table == "of_node_access_logs" {
			query, args = tx.Statement.SQL.String(), tx.Statement.Vars
		}
	}))
	_, err = store.AccessLogs.List(t.Context(), model.OpenFlareAccessLogQuery{RequestID: strings.Repeat("a", 32), PageSize: 2})
	require.NoError(t, err)
	require.NotEmpty(t, query)
	var plan []struct{ Detail string }
	require.NoError(t, db.Raw("EXPLAIN QUERY PLAN "+query, args...).Scan(&plan).Error)
	require.NotEmpty(t, plan)
	require.Contains(t, plan[0].Detail, "SEARCH of_node_access_logs USING INDEX idx_node_access_request_id")
}

func exerciseDetails(t *testing.T, store logstore.AccessLogStore, seedExpired func(m.RequestDetail)) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	require.NoError(t, store.EnsurePartitions(ctx, now, now))
	row := m.NodeAccessLog{ID: 321, NodeID: "detail-edge", LoggedAt: now, RequestID: strings.Repeat("a", 32), Host: "detail.example", Path: "/public",
		WAFAction: "observed", DetailState: "collected", SiteRouteID: 35, SiteReleaseSequence: 9, SitePayloadChecksum: strings.Repeat("c", 64)}
	require.NoError(t, store.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{row}))
	find := func() *model.OpenFlareAccessLog {
		parents, err := store.List(ctx, model.OpenFlareAccessLogQuery{NodeID: row.NodeID, RequestID: row.RequestID})
		require.NoError(t, err)
		require.Len(t, parents, 1)
		return parents[0]
	}
	parent := find()
	_, err := store.OpenRequestDetail(ctx, parent)
	require.ErrorIs(t, err, logstore.ErrRequestDetailUnavailable)
	require.NoError(t, store.CheckRequestDetailsEmpty(ctx))
	body := `{"page":"53"}`
	p := m.RequestProjection{Headers: []m.ProjectedHeader{{Name: "cookie"}, {Name: "cookie"}}, BodyState: "projected", Body: &body}
	expiry := now.Add(24 * time.Hour)
	d := m.RequestDetail{AccessLogID: row.ID, LoggedAt: row.LoggedAt, RequestID: row.RequestID, NodeID: row.NodeID, SiteRouteID: row.SiteRouteID, SiteReleaseSequence: row.SiteReleaseSequence,
		SitePayloadChecksum: row.SitePayloadChecksum, Projection: p.Canonical(), ExpiresAtUnixUs: expiry.UnixMicro()}
	bad := d
	bad.Projection = `{"headers":[{"name":"cookie","value":"PRIVATE"}],"body_state":"absent"}`
	err = store.BatchInsertRequestDetails(ctx, []m.RequestDetail{bad})
	require.ErrorIs(t, err, logstore.ErrRequestDetailUnavailable)
	require.NotContains(t, err.Error(), "PRIVATE")
	bad = d
	bad.ExpiresAtUnixUs = now.UnixMicro()
	require.ErrorIs(t, store.BatchInsertRequestDetails(ctx, []m.RequestDetail{bad}), logstore.ErrRequestDetailUnavailable)
	require.ErrorIs(t, store.BatchInsertRequestDetails(ctx, []m.RequestDetail{d, d}), logstore.ErrRequestDetailUnavailable)
	require.NoError(t, store.CheckRequestDetailsEmpty(ctx))
	require.NoError(t, store.BatchInsertRequestDetails(ctx, []m.RequestDetail{d}))
	err = store.CheckRequestDetailsEmpty(ctx)
	require.ErrorIs(t, err, logstore.ErrRequestDetailsPending)
	require.ErrorContains(t, err, "live=true, expired=false")
	live := model.OpenFlareAccessLogQuery{DetailLiveAtUnixUs: time.Now().UnixMicro(), Since: now.Add(-time.Hour), Until: now.Add(time.Hour), PageSize: 20}
	selected, err := store.List(ctx, live)
	require.NoError(t, err)
	require.Len(t, selected, 1)
	require.Equal(t, parent.RequestID, selected[0].RequestID)
	live.DetailLiveAtUnixUs = expiry.UnixMicro()
	n, _, _, err := store.Count(ctx, live)
	require.NoError(t, err)
	require.Zero(t, n)
	read, err := store.OpenRequestDetail(ctx, parent)
	require.NoError(t, err)
	p.ExpiresAtUnixUs = expiry.UnixMicro()
	require.Equal(t, p, *read)
	encoded, err := json.Marshal(find())
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "cookie")
	for _, change := range []func(*model.OpenFlareAccessLog){
		func(q *model.OpenFlareAccessLog) { q.NodeID = "other" },
		func(q *model.OpenFlareAccessLog) { q.RequestID = strings.Repeat("b", 32) },
		func(q *model.OpenFlareAccessLog) { q.SiteRouteID++ },
		func(q *model.OpenFlareAccessLog) { q.SiteReleaseSequence++ },
		func(q *model.OpenFlareAccessLog) { q.SitePayloadChecksum = strings.Repeat("d", 64) },
		func(q *model.OpenFlareAccessLog) { q.LoggedAt = q.LoggedAt.Add(time.Microsecond) },
		func(q *model.OpenFlareAccessLog) { q.DetailState = "disabled" },
	} {
		other := *parent
		change(&other)
		_, err = store.OpenRequestDetail(ctx, &other)
		require.ErrorIs(t, err, logstore.ErrRequestDetailUnavailable)
	}
	count, err := store.DeleteExpiredRequestDetails(ctx, expiry.Add(-time.Microsecond))
	require.NoError(t, err)
	require.Zero(t, count)
	count, err = store.DeleteExpiredRequestDetails(ctx, expiry)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	require.Equal(t, parent, find())
	require.NoError(t, store.CheckRequestDetailsEmpty(ctx))
	// Simulate a retained, already-expired row before the next daily sweep.
	d.ExpiresAtUnixUs = now.Add(time.Minute).UnixMicro()
	seedExpired(d)
	expired, err := store.OpenRequestDetail(ctx, parent)
	require.Nil(t, expired)
	require.ErrorIs(t, err, logstore.ErrRequestDetailExpired)
	err = store.CheckRequestDetailsEmpty(ctx)
	require.ErrorIs(t, err, logstore.ErrRequestDetailsPending)
	require.ErrorContains(t, err, "live=false, expired=true")
	count, err = store.DeleteByNodeBefore(ctx, row.NodeID, now.Add(time.Second))
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	require.NoError(t, store.CheckRequestDetailsEmpty(ctx))
}
