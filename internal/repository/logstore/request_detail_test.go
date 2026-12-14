// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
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

		// Verify encrypted storage at rest in of_request_details.detail_json and AAD tampering resistance.
		now := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
		row := m.NodeAccessLog{
			ID: 654, NodeID: "enc-edge", LoggedAt: now, RequestID: strings.Repeat("e", 32),
			Host: "enc.example", Path: "/login", WAFAction: "blocked", DetailState: "collected",
			SiteRouteID: 36, SiteReleaseSequence: 10, SitePayloadChecksum: strings.Repeat("f", 64),
		}
		require.NoError(t, store.AccessLogs.BatchInsertNodeAccessLogs(t.Context(), []m.NodeAccessLog{row}))
		parents, err := store.AccessLogs.List(t.Context(), model.OpenFlareAccessLogQuery{NodeID: row.NodeID, RequestID: row.RequestID})
		require.NoError(t, err)
		require.Len(t, parents, 1)

		secretBody := `{"password":"SECRET_BODY_PASSWORD"}`
		cookieVal := "sid=SECRET_COOKIE_TOKEN"
		proj := m.RequestProjection{
			Query:          "token=SECRET_QUERY_TOKEN",
			Headers:        []m.ProjectedHeader{{Name: "cookie", Value: &cookieVal}},
			BodyState:      "projected",
			Body:           &secretBody,
			BodyTruncated:  true,
		}
		expiry := now.Add(24 * time.Hour)
		detail := m.RequestDetail{
			AccessLogID: row.ID, LoggedAt: row.LoggedAt, RequestID: row.RequestID, NodeID: row.NodeID,
			SiteRouteID: row.SiteRouteID, SiteReleaseSequence: row.SiteReleaseSequence, SitePayloadChecksum: row.SitePayloadChecksum,
			Projection: proj.Canonical(), ExpiresAtUnixUs: expiry.UnixMicro(),
		}
		require.NoError(t, store.AccessLogs.BatchInsertRequestDetails(t.Context(), []m.RequestDetail{detail}))

		var stored string
		require.NoError(t, conn.Raw("SELECT detail_json FROM of_request_details WHERE access_log_id = ?", row.ID).Scan(&stored).Error)
		require.True(t, strings.HasPrefix(stored, "enc:v1:"))
		require.NotContains(t, stored, "SECRET_BODY_PASSWORD")
		require.NotContains(t, stored, "SECRET_COOKIE_TOKEN")
		require.NotContains(t, stored, "SECRET_QUERY_TOKEN")

		opened, err := store.AccessLogs.OpenRequestDetail(t.Context(), parents[0])
		require.NoError(t, err)
		proj.ExpiresAtUnixUs = expiry.UnixMicro()
		require.Equal(t, proj, *opened)

		// Wrong SessionSecret must reject decryption.
		prevSecret := config.Config.App.SessionSecret
		config.Config.App.SessionSecret = "wrong-secret-for-decryption-test"
		_, err = store.AccessLogs.OpenRequestDetail(t.Context(), parents[0])
		require.ErrorIs(t, err, logstore.ErrRequestDetailUnavailable)
		config.Config.App.SessionSecret = prevSecret

		// Tampering with stored ciphertext must fail authentication.
		require.NoError(t, conn.Exec("UPDATE of_request_details SET detail_json = ? WHERE access_log_id = ?", stored+"A", row.ID).Error)
		_, err = store.AccessLogs.OpenRequestDetail(t.Context(), parents[0])
		require.ErrorIs(t, err, logstore.ErrRequestDetailUnavailable)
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
	cookieA := "sid=raw-a"
	cookieB := "csrf=raw-b"
	authVal := "Bearer " + strings.Repeat("x", 1500)
	body := base64.StdEncoding.EncodeToString([]byte{0x1f, 0x8b, 0x08, 0x00, 0xff})
	p := m.RequestProjection{
		Query:         "token=raw-query",
		Headers:       []m.ProjectedHeader{{Name: "cookie", Value: &cookieA}, {Name: "cookie", Value: &cookieB}, {Name: "authorization", Value: &authVal}},
		BodyState:     "projected",
		Body:          &body,
		BodyEncoding:  "base64",
		BodyTruncated: true,
	}
	expiry := now.Add(24 * time.Hour)
	d := m.RequestDetail{AccessLogID: row.ID, LoggedAt: row.LoggedAt, RequestID: row.RequestID, NodeID: row.NodeID, SiteRouteID: row.SiteRouteID, SiteReleaseSequence: row.SiteReleaseSequence,
		SitePayloadChecksum: row.SitePayloadChecksum, Projection: p.Canonical(), ExpiresAtUnixUs: expiry.UnixMicro()}
	bad := d
	bad.Projection = `{"headers":[{"name":"invalid name","value":"SECRET"}],"body_state":"absent"}`
	err = store.BatchInsertRequestDetails(ctx, []m.RequestDetail{bad})
	require.ErrorIs(t, err, logstore.ErrRequestDetailUnavailable)
	require.NotContains(t, err.Error(), "SECRET")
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
