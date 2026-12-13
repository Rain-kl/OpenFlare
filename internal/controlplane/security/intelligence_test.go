// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntelligenceBackfill(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		st, err := logstore.Active(ctx)
		require.NoError(t, err)
		tables, err := st.AccessLogs.IntelligenceTables(ctx)
		require.NoError(t, err)
		require.Len(t, tables, 4)
		base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		require.NoError(t, st.AccessLogs.EnsurePartitions(ctx, base, time.Now()))
		ip := netip.MustParseAddr("192.0.2.9")
		hit := func(id uint64, minute int) m.NodeAccessLog {
			at := base.Add(time.Duration(minute) * time.Minute)
			rule := uint32(9)
			return m.NodeAccessLog{ID: id, NodeID: "edge", LoggedAt: at, StartedAtUnixUs: at.UnixMicro(), RemoteAddr: ip.String(), PeerAddr: ip.String(), ClientIPSource: "peer", SiteRouteID: 5, SiteReleaseSequence: 2, SitePayloadChecksum: strings.Repeat("a", 64), Host: "test.example", RequestID: fmt.Sprintf("%032x", id), WAFAction: "blocked", DetectionCount: 1, SecurityEvents: []m.RequestSecurityEvent{{EventID: fmt.Sprintf("%032x", id+1000), RuleID: &rule, RuleLevel: "enabled", Reason: "attack_protection"}}}
		}
		ordinary := hit(3, 0)
		ordinary.RemoteAddr = "192.0.2.10"
		ordinary.WAFAction = "observed"
		ordinary.StatusCode = 429
		legacy := m.NodeAccessLog{ID: 4, NodeID: "edge", LoggedAt: base, RemoteAddr: "192.0.2.11"}
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{hit(1, 0), hit(2, 8), ordinary, legacy}))
		before := time.Now()
		step := func(more bool) {
			t.Helper()
			got, _, err := AnalyzeNextPage(ctx)
			require.NoError(t, err)
			require.Equal(t, more, got)
		}
		step(true)
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyIntelligenceEngineEnabled, "false"))
		step(false)
		p, err := ReadProgress(ctx)
		require.NoError(t, err)
		require.Zero(t, p.Processed)
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyIntelligenceEngineEnabled, "true"))
		step(false)
		step(false)
		asOf := time.Now()
		read := func(at time.Time) map[netip.Addr]Review {
			v, err := ReadReviews(ctx, []netip.Addr{ip, ip.Next(), ip.Next().Next()}, at)
			require.NoError(t, err)
			return v
		}
		require.Empty(t, read(before))
		v := read(asOf)
		require.Len(t, v, 3)
		require.Equal(t, 2, v[ip].Score)
		require.Equal(t, 1, v[ip.Next()].Eligible)
		require.Zero(t, v[ip.Next()].Score)
		require.Zero(t, v[ip.Next().Next()].Eligible)
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{hit(5, 4)}))
		step(true)
		step(false)
		require.Equal(t, 1, read(time.Now())[ip].Score)
		require.Equal(t, 2, read(asOf)[ip].Score)
		p, err = ReadProgress(ctx)
		require.NoError(t, err)
		require.Len(t, p.Findings, 1)
		require.Equal(t, 1, p.Findings[0].Episodes)
	})
}

type busySourceStore struct {
	logstore.AccessLogStore
	calls    int
	counted  []string
	countErr error
}

func (s *busySourceStore) AssessmentRequestCounts(_ context.Context, ips []string, _ uint64, _ time.Time) (map[string]uint64, error) {
	s.counted = append(s.counted, ips...)
	return map[string]uint64{ips[0]: logstore.AssessmentRequestLimit + 1}, s.countErr
}

func (s *busySourceStore) AssessmentRequests(_ context.Context, ips []string, _ uint64, _ time.Time, single bool) ([]m.NodeAccessLog, error) {
	s.calls++
	if !single {
		return nil, logstore.ErrAssessmentPageFull
	}
	return []m.NodeAccessLog{{RemoteAddr: ips[0], LoggedAt: time.Now()}}, nil
}

func TestBusySourceCommitsOnlyConsumedPrefix(t *testing.T) {
	logs := new(busySourceStore)
	ips := []string{"192.0.2.1", "192.0.2.2", "192.0.2.3", "192.0.2.4"}
	for len(ips) > 0 {
		rows, n, err := assessSources(t.Context(), logs, ips, 4, time.Now().Add(-time.Hour))
		require.NoError(t, err)
		require.Equal(t, 1, n)
		require.Len(t, rows, 1)
		require.Equal(t, ips[0], rows[0].RemoteAddr)
		ips = ips[n:]
	}
	require.Equal(t, 7, logs.calls)
	require.Equal(t, []string{"192.0.2.1", "192.0.2.2"}, logs.counted)
}

func TestAssessmentCountFailureDoesNotAdvance(t *testing.T) {
	logs := &busySourceStore{countErr: context.Canceled}
	ips := []string{"192.0.2.1", "192.0.2.2", "192.0.2.3", "192.0.2.4"}
	rows, n, err := assessSources(t.Context(), logs, ips, 4, time.Now().Add(-time.Hour))
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, n)
	require.Empty(t, rows)
}

func TestReviewStrategyIndependence(t *testing.T) {
	start := time.Now().UTC().Add(-time.Hour)
	rows := make([]m.NodeAccessLog, 11)
	for i := range rows {
		at := start.Add(time.Duration(i) * time.Millisecond)
		rows[i] = m.NodeAccessLog{ID: uint64(i + 1), NodeID: "edge", RemoteAddr: "192.0.2.42", Host: "test.example", SiteRouteID: 5, SiteReleaseSequence: 2, SitePayloadChecksum: strings.Repeat("a", 64), RequestID: fmt.Sprintf("%032x", i+1), LoggedAt: at, StartedAtUnixUs: at.UnixMicro(), ClientIPSource: "peer", StatusCode: 403, Path: []string{"/.ENV?debug=1", "/admin/config.php"}[i%2]}
	}
	check := func(scans, series, episodes int) {
		t.Helper()
		got, err := scoreRequests(t.Context(), rows)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, scans, got[0].ScanHits)
		require.Equal(t, series, got[0].SeriesHits)
		require.Equal(t, episodes, got[0].Episodes)
	}
	check(1, 0, 1)
	rule := uint32(9)
	for i := range rows {
		rows[i].WAFAction = "blocked"
		rows[i].DetectionCount = 1
		rows[i].SecurityEvents = []m.RequestSecurityEvent{{RuleID: &rule, RuleLevel: "enabled", Reason: "attack_protection"}}
	}
	check(1, 2, 1)
	for i := range rows {
		rows[i].WAFAction = ""
		rows[i].StatusCode = 429
	}
	check(0, 1, 0)
	for i := range rows {
		rows[i].StatusCode = 421
		rows[i].Path = fmt.Sprintf("/.env?request=%d", i)
	}
	check(0, 0, 0)
}

func TestAssessmentTrendCountsRetainedScoresPerWindow(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		now := time.Date(2026, 12, 1, 12, 1, 40, 0, time.UTC)
		start := now.Truncate(time.Minute).Add(-time.Hour)
		for _, v := range []struct {
			ip string
			at time.Duration
		}{
			{"192.0.2.1", -time.Microsecond}, {"192.0.2.1", 0}, {"192.0.2.1", time.Second}, {"2001:db8::2", time.Second}, {"192.0.2.1", time.Minute}, {"2001:db8::3", time.Hour},
		} {
			require.NoError(t, conn.Create(&store.AssessmentRow{RemoteAddr: v.ip, AssessedUs: start.Add(v.at).UnixMicro(), ModelVersion: "example"}).Error)
		}
		points, err := AssessmentTrend(t.Context(), 1, now)
		require.NoError(t, err)
		require.Len(t, points, 60)
		require.Equal(t, start, points[0].At)
		require.EqualValues(t, 2, *points[0].IPs)
		require.EqualValues(t, 1, *points[1].IPs)
		for _, p := range points[2:] {
			require.Nil(t, p.IPs)
		}
		for hours, n := range map[int]int{6: 72, 24: 48} {
			p, e := AssessmentTrend(t.Context(), hours, now)
			require.NoError(t, e)
			require.Len(t, p, n)
		}
		_, err = AssessmentTrend(t.Context(), 48, now)
		require.Error(t, err)
	})
}
