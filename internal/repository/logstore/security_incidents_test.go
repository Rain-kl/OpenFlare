// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"fmt"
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

func TestSecurityIncidents(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		s, err := logstore.BuildForMigration(t.Context(), dialect)
		require.NoError(t, err)
		exerciseSecurityIncidents(t, s.AccessLogs)
	})
}

func exerciseSecurityIncidents(t *testing.T, s logstore.AccessLogStore) {
	t.Helper()
	ctx := t.Context()
	start := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour + 5*time.Minute - time.Microsecond)
	delta := model.IncidentGap
	makeHit := func(id, route uint64, at time.Duration, ip, host, action string) m.NodeAccessLog {
		r := m.NodeAccessLog{ID: id, NodeID: "test", RequestID: fmt.Sprintf("%032x", id), RemoteAddr: ip, Host: host, Region: "region-1", WAFAction: action, LoggedAt: start.Add(at)}
		if route > 0 {
			r.SiteRouteID = route
			r.SiteReleaseSequence = 1
			r.SitePayloadChecksum = strings.Repeat("a", 64)
		}
		return r
	}
	const host = "site.example"
	const ip = "192.0.2.50"
	rows := []m.NodeAccessLog{
		makeHit(1, 11, 0, ip, host, "blocked"),
		makeHit(2, 11, time.Microsecond, ip, host, "observed"),
		makeHit(3, 11, delta, ip, host, "blocked"),
		makeHit(4, 11, 2*delta, ip, host, "observed"),
		makeHit(5, 11, delta*2, ip, host, ""),
		makeHit(6, 12, 0, ip, host, "observed"),
		makeHit(7, 11, 0, "192.0.2.51", host, "observed"),
		makeHit(8, 11, 0, ip, host+".other", "observed"),
		makeHit(9, 0, 0, ip, host, "observed"),
		makeHit(10, 11, delta, ip, host, "observed"),
		makeHit(11, 11, 3*delta+time.Microsecond, ip, host, "observed"),
		makeHit(12, 11, 3*delta, "192.0.2.52", host, "observed"),
		makeHit(13, 11, 3*delta-time.Microsecond, "192.0.2.53", host, "observed"),
	}
	rows[0].DetectionCount = 2
	rows[0].DetectionsTruncated = 1
	rows[0].SecurityEvents = []m.RequestSecurityEvent{{EventID: primaryEvent, Reason: "rule"}, {EventID: secondaryEvent, Reason: "policy"}}
	q := model.IncidentQuery{Since: start, Until: start.Add(4 * delta), ActiveSince: start.Add(3 * delta), PageSize: 16}
	require.NoError(t, s.EnsurePartitions(ctx, q.Since, q.Until))
	require.NoError(t, s.BatchInsertNodeAccessLogs(ctx, rows))
	list, err := s.SecurityIncidents(ctx, q)
	require.NoError(t, err)
	require.Len(t, list, 9)
	// For this site and IP 299.999999 s joins, 300 and 300.000001 s each split.
	require.Equal(t, rows[10].LoggedAt.UnixMicro(), list[0].FirstUs)
	require.Equal(t, rows[3].LoggedAt.UnixMicro(), list[3].FirstUs)
	require.EqualValues(t, 1, list[3].Requests)
	// A last hit 299.999999 s ago remains active, 300 and 300.000001 s do not.
	require.Equal(t, q.ActiveSince.UnixMicro(), list[1].LastUs)
	require.Equal(t, q.ActiveSince.UnixMicro()-1, list[2].LastUs)
	require.EqualValues(t, 1, list[0].Requests)
	require.EqualValues(t, 4, list[4].Requests)
	require.EqualValues(t, 2, list[4].Blocked)
	require.EqualValues(t, 2, list[4].DetectionCount)
	require.EqualValues(t, 1, list[4].Truncated)
	require.Equal(t, start.UnixMicro(), list[4].FirstUs)
	require.Equal(t, rows[2].LoggedAt.UnixMicro(), list[4].LastUs)
	for _, r := range list {
		filter := model.OpenFlareAccessLogQuery{SiteRouteID: &r.SiteRouteID, ExactHost: r.Host, RemoteAddr: r.RemoteAddr, ExactRemoteAddr: true, WAFAction: "all", Since: time.UnixMicro(r.FirstUs).UTC(), Until: time.UnixMicro(r.LastUs + 1).UTC(), PageSize: 20}
		n, _, _, e := s.Count(ctx, filter)
		require.NoError(t, e)
		require.Equal(t, r.Requests, n)
	}
	profiles := model.OpenFlareAccessLogQuery{Since: q.Since, Until: q.Until, RemoteAddr: ip, ExactRemoteAddr: true, WAFAction: "all", SortBy: "total_requests", SortOrder: "desc", PageSize: 20}
	entries, err := s.IPSummaries(ctx, profiles, time.Time{})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.EqualValues(t, 9, entries[0].TotalRequests)
	count, err := s.CountIPSummaries(ctx, profiles)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	observations, err := s.SiteObservations(ctx, q.Until, 100)
	require.NoError(t, err)
	require.ElementsMatch(t, []model.SiteObservations{
		{SiteRouteID: 11, LastUs: rows[10].LoggedAt.UnixMicro(), Ongoing: 1, Blocked: 2, Requests: 10},
		{SiteRouteID: 12, LastUs: start.UnixMicro(), Requests: 1},
		{SiteRouteID: 0, LastUs: start.UnixMicro(), Requests: 1},
	}, observations)
	q.State = "ongoing"
	active, err := s.SecurityIncidents(ctx, q)
	require.NoError(t, err)
	require.Equal(t, list[:1], active)
	q.State = "ended"
	past, err := s.SecurityIncidents(ctx, q)
	require.NoError(t, err)
	require.Equal(t, list[1:], past)
	q.State = ""
	q.PageSize, q.Page = 2, 1
	paged, err := s.SecurityIncidents(ctx, q)
	require.NoError(t, err)
	require.Equal(t, list[2:5], paged)
}
