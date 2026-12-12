// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAccessRequestContext(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		store, err := logstore.BuildForMigration(t.Context(), dialect)
		require.NoError(t, err)
		exerciseRequestContext(t, store.AccessLogs)
	})
}

func exerciseRequestContext(t *testing.T, s logstore.AccessLogStore) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, s.EnsurePartitions(ctx, now, now))
	const id = "0123456789abcdef0123456789abcdef"
	input := &model.OpenFlareAccessLog{
		ID: 101, NodeID: "edge-a", LoggedAt: now, RemoteAddr: "192.0.2.1", Host: "test.example", Path: "/one",
		RequestID: id, StartedAtUnixUs: now.UnixMicro() - 100, PeerAddr: "2001:db8::1", ClientIPSource: "trusted_proxy",
		SiteRouteID: 91, SiteReleaseSequence: 77, SitePayloadChecksum: id + id,
	}
	var rows []m.NodeAccessLog
	logstore.SetAccessLogHooks(logstore.AccessLogHooks{QueueNodeAccessLogs: func(batch []m.NodeAccessLog) { rows = batch }})
	t.Cleanup(func() { logstore.SetAccessLogHooks(logstore.AccessLogHooks{}) })
	require.NoError(t, s.InsertBatch(ctx, []*model.OpenFlareAccessLog{input, {ID: 102, NodeID: input.NodeID, LoggedAt: now, RemoteAddr: input.RemoteAddr, Host: input.Host, Path: "/legacy"}}))
	require.Len(t, rows, 2)
	require.NoError(t, s.BatchInsertNodeAccessLogs(ctx, rows))
	query := model.OpenFlareAccessLogQuery{RequestID: id, NodeID: input.NodeID}
	count, _, _, err := s.Count(ctx, query)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	found, err := s.List(ctx, query)
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.Equal(t, input.RequestID, found[0].RequestID)
	require.Equal(t, now, found[0].LoggedAt)
	require.Equal(t, input.StartedAtUnixUs, found[0].StartedAtUnixUs)
	require.Equal(t, input.PeerAddr, found[0].PeerAddr)
	require.Equal(t, input.ClientIPSource, found[0].ClientIPSource)
	require.Equal(t, input.SiteRouteID, found[0].SiteRouteID)
	require.Equal(t, input.SiteReleaseSequence, found[0].SiteReleaseSequence)
	require.Equal(t, input.SitePayloadChecksum, found[0].SitePayloadChecksum)
	query.NodeID = "other"
	found, err = s.List(ctx, query)
	require.NoError(t, err)
	require.Empty(t, found)
	exported, err := s.ListForMigration(ctx, 100, 2)
	require.NoError(t, err)
	require.Len(t, exported, 2)
	require.Equal(t, id, exported[0].RequestID)
	require.Equal(t, input.StartedAtUnixUs, exported[0].StartedAtUnixUs)
	require.Equal(t, input.PeerAddr, exported[0].PeerAddr)
	require.Equal(t, input.ClientIPSource, exported[0].ClientIPSource)
	require.Equal(t, input.SiteRouteID, exported[0].SiteRouteID)
	require.Equal(t, input.SiteReleaseSequence, exported[0].SiteReleaseSequence)
	require.Equal(t, input.SitePayloadChecksum, exported[0].SitePayloadChecksum)
	require.Empty(t, exported[1].RequestID)
	require.Zero(t, exported[1].StartedAtUnixUs)
	require.Empty(t, exported[1].PeerAddr)
	require.Empty(t, exported[1].ClientIPSource)
	require.Zero(t, exported[1].SiteRouteID)
	require.Zero(t, exported[1].SiteReleaseSequence)
	require.Empty(t, exported[1].SitePayloadChecksum)

	invalid := rows[0]
	invalid.ID = 103
	invalid.RequestID = "00000000000000000000000000000000"
	require.Error(t, s.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{invalid}))
	invalid.RequestID = id
	invalid.SiteReleaseSequence = 0
	require.Error(t, s.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{invalid}))
	invalid.SiteReleaseSequence = input.SiteReleaseSequence
	invalid.SitePayloadChecksum = "not-a-digest"
	require.Error(t, s.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{invalid}))
	invalid.SitePayloadChecksum = input.SitePayloadChecksum
	invalid.RequestID = ""
	require.Error(t, s.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{invalid}))
	invalid.RequestID = id
	invalid.ClientIPSource = "other"
	require.Error(t, s.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{invalid}))
}
