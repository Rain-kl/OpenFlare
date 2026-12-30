// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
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

const (
	primaryEvent   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	secondaryEvent = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	eventPlanSQL   = "SELECT request_id FROM of_request_security_events WHERE event_id = ? LIMIT 2"
)

func TestAccessRequestContext(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		store, err := logstore.BuildForMigration(t.Context(), dialect)
		require.NoError(t, err)
		exerciseRequestContext(t, store.AccessLogs)
		if dialect == "postgres" {
			var lines []string
			require.NoError(t, conn.Raw("EXPLAIN "+eventPlanSQL, secondaryEvent).Scan(&lines).Error)
			require.Contains(t, strings.Join(lines, " "), "Index Cond:")
		} else {
			var lines []struct{ Detail string }
			require.NoError(t, conn.Raw("EXPLAIN QUERY PLAN "+eventPlanSQL, secondaryEvent).Scan(&lines).Error)
			require.NotEmpty(t, lines)
			require.Contains(t, lines[0].Detail, "SEARCH of_request_security_events USING INDEX")
		}
		require.NoError(t, conn.Where("event_id = ?", secondaryEvent).Delete(&m.RequestSecurityEvent{}).Error)
		require.ErrorContains(t, store.AccessLogs.CheckAccessLogExport(t.Context(), time.Now()), "inconsistent request security events")
		_, err = store.AccessLogs.ListForMigration(t.Context(), 100, 2)
		require.ErrorContains(t, err, "inconsistent request security events")
		checkEventExpiry(t, store.AccessLogs)
	})
}

func exerciseRequestContext(t *testing.T, s logstore.AccessLogStore) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, s.EnsurePartitions(ctx, now, now))
	const id = "0123456789abcdef0123456789abcdef"
	var primaryRule uint32 = 4294967295
	var groupID int64 = 19
	input := &model.OpenFlareAccessLog{
		ID: 101, NodeID: "edge-a", LoggedAt: now, RemoteAddr: "192.0.2.1", Host: "test.example", Path: "/one",
		RequestID: id, StartedAtUnixUs: now.UnixMicro() - 100, PeerAddr: "2001:db8::1", ClientIPSource: "trusted_proxy",
		SiteRouteID: 91, SiteReleaseSequence: 77, SitePayloadChecksum: id + id,
		CacheStatus: "-", CacheReason: "origin_error",
		StatusCode: 502, ErrorReason: "origin_dns", ErrorOrigin: "c1:10881", OriginAttempts: 2,
		WAFAction: "observed", DetectionCount: 2, DetectionsTruncated: 1, DetailState: "collected", HTTPMethod: "PATCH",
		SecurityEvents: []m.RequestSecurityEvent{
			{EventID: primaryEvent, FlowID: 7, FlowNodeID: "first", Reason: "rule", RuleID: &primaryRule, RuleLevel: "observe", AttackGroupID: &groupID},
			{EventID: secondaryEvent, FlowID: 8, FlowNodeID: "second", Reason: "policy"},
		},
	}
	rows := logstore.AccessRows([]*model.OpenFlareAccessLog{input, {ID: 102, NodeID: input.NodeID, LoggedAt: now, RemoteAddr: input.RemoteAddr, Host: input.Host, Path: "/legacy"}})
	require.Len(t, rows, 2)
	require.NoError(t, s.BatchInsertNodeAccessLogs(ctx, rows))
	got, err := s.RequestIDByEvent(ctx, secondaryEvent)
	require.NoError(t, err)
	require.Equal(t, id, got)
	none, err := s.RequestIDByEvent(ctx, id)
	require.NoError(t, err)
	require.Empty(t, none)
	require.NoError(t, s.CheckAccessLogExport(ctx, now))
	filtered := model.OpenFlareAccessLogQuery{Since: now.Add(-time.Hour), Until: now.Add(time.Hour), HTTPMethod: "PATCH", WAFAction: "all", DetailState: "collected", MatchedRuleID: primaryRule, PageSize: 20}
	selected, err := s.List(ctx, filtered)
	require.NoError(t, err)
	require.Len(t, selected, 1)
	require.Equal(t, id, selected[0].RequestID)
	matched, _, _, err := s.Count(ctx, filtered)
	require.NoError(t, err)
	require.EqualValues(t, 1, matched)
	trend, err := s.IPTrend(ctx, filtered, 60)
	require.NoError(t, err)
	require.Len(t, trend, 1)
	require.EqualValues(t, 1, trend[0].RequestCount)
	require.EqualValues(t, 1, trend[0].SecurityHits)
	filtered.MatchedRuleID--
	matched, _, _, err = s.Count(ctx, filtered)
	require.NoError(t, err)
	require.Zero(t, matched)
	query := model.OpenFlareAccessLogQuery{RequestID: got, NodeID: input.NodeID}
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
	require.EqualValues(t, 2, found[0].DetectionCount)
	require.EqualValues(t, 1, found[0].DetectionsTruncated)
	require.Equal(t, input.HTTPMethod, found[0].HTTPMethod)
	require.Equal(t, input.DetailState, found[0].DetailState)
	require.Equal(t, input.CacheReason, found[0].CacheReason)
	require.Equal(t, input.ErrorReason, found[0].ErrorReason)
	require.Equal(t, input.ErrorOrigin, found[0].ErrorOrigin)
	require.Equal(t, input.OriginAttempts, found[0].OriginAttempts)
	require.Len(t, found[0].SecurityEvents, 2)
	for i, event := range found[0].SecurityEvents {
		want := input.SecurityEvents[i]
		want.RequestID = id
		want.NodeID = input.NodeID
		want.AccessLogID = input.ID
		want.LoggedAt = now
		want.Ordinal = int16(i + 1)
		require.Equal(t, want, event)
	}
	all, err := s.List(ctx, model.OpenFlareAccessLogQuery{NodeID: input.NodeID})
	require.NoError(t, err)
	require.Len(t, all, 2)
	for _, row := range all {
		require.Empty(t, row.SecurityEvents)
	}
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
	require.Equal(t, input.DetailState, exported[0].DetailState)
	require.Empty(t, exported[1].DetailState)
	require.Equal(t, input.HTTPMethod, exported[0].HTTPMethod)
	require.Empty(t, exported[1].HTTPMethod)

	invalid := rows[0]
	invalid.ID = 103
	invalid.SecurityEvents = nil
	require.Error(t, s.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{invalid}))
	invalid.DetectionCount = 0
	invalid.DetectionsTruncated = 0
	invalid.HTTPMethod = "PRIVATE"
	require.Error(t, s.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{invalid}))
	invalid.HTTPMethod = ""
	invalid.DetailState = "unknown"
	require.Error(t, s.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{invalid}))
	invalid.DetailState = "collected"
	invalid.WAFAction = ""
	require.Error(t, s.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{invalid}))
	invalid.DetailState = ""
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

func checkEventExpiry(t *testing.T, s logstore.AccessLogStore) {
	t.Helper()
	ctx := t.Context()
	cutoff := time.Now().UTC().Add(time.Minute)
	n, err := s.DeleteByNodeBefore(ctx, "other", cutoff)
	require.NoError(t, err)
	require.Zero(t, n)
	id, err := s.RequestIDByEvent(ctx, primaryEvent)
	require.NoError(t, err)
	require.NotEmpty(t, id)
	n, err = s.DeleteByNodeBefore(ctx, "edge-a", cutoff)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	id, err = s.RequestIDByEvent(ctx, primaryEvent)
	require.NoError(t, err)
	require.Empty(t, id)
}
