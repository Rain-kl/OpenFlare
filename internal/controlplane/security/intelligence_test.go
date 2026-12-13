// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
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

func scoreRequests(ctx context.Context, requests []m.NodeAccessLog) ([]store.AssessmentRow, error) {
	return scoreRequestsAt(ctx, requests, time.Now().UTC().UnixMicro())
}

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

func (s *busySourceStore) AssessmentRequests(_ context.Context, ips []string, _ uint64, _ time.Time, single bool) ([]m.NodeAccessLog, bool, error) {
	s.calls++
	if !single {
		return nil, false, logstore.ErrAssessmentPageFull
	}
	return []m.NodeAccessLog{{RemoteAddr: ips[0], LoggedAt: time.Now()}}, true, nil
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
		require.True(t, rows[0].WindowTruncated)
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

func scanReviewRows() []m.NodeAccessLog {
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	rows := make([]m.NodeAccessLog, 500)
	for i := range rows {
		at := start.Add(time.Duration(i/250)*10*time.Minute + time.Duration(i%250)*time.Millisecond)
		rows[i] = m.NodeAccessLog{ID: uint64(i + 1), RequestID: fmt.Sprintf("%032x", i+1),
			NodeID: "edge", Host: "demo.example", RemoteAddr: "192.0.2.35", PeerAddr: "192.0.2.35", ClientIPSource: "peer",
			LoggedAt: at, StartedAtUnixUs: at.UnixMicro(), StatusCode: 421, Path: fmt.Sprintf("/items/%d", i%11)}
	}
	return rows
}

func TestScanReviewIntensity(t *testing.T) {
	rows := scanReviewRows()
	check := func(input []m.NodeAccessLog, episodes, score int) {
		t.Helper()
		got, err := scoreRequests(t.Context(), input)
		require.NoError(t, err)
		require.Len(t, got, 1)
		r := review(got[0])
		require.Equal(t, episodes, r.Episodes)
		require.Equal(t, score, r.Score)
	}
	// Two reports, not 500 incidents. Each peak discounts the first 32
	// rejections out of 250, so floor(100*218/250) = 87.
	check(rows, 2, 87)
	duplicate := slices.Clone(rows)
	slices.Reverse(duplicate)
	for i := range duplicate {
		duplicate[i].NodeID = "another"
	}
	check(append(duplicate, rows...), 2, 87)
	for _, tt := range []struct {
		name            string
		change          func(int, *m.NodeAccessLog)
		episodes, score int
	}{
		{"normal", func(_ int, r *m.NodeAccessLog) { r.StatusCode = 200 }, 0, 0},
		{"broken links", func(_ int, r *m.NodeAccessLog) { r.StatusCode = 404 }, 0, 0},
		{"same path", func(i int, r *m.NodeAccessLog) { r.Path = fmt.Sprintf("/items?q=%d", i) }, 0, 0},
		{"host isolation", func(i int, r *m.NodeAccessLog) { r.Host = fmt.Sprintf("%d.demo.example", i%10) }, 0, 0},
		{"origin misdirection", func(_ int, r *m.NodeAccessLog) {
			r.SiteRouteID = 1
			r.SiteReleaseSequence = 1
			r.SitePayloadChecksum = strings.Repeat("a", 64)
		}, 2, 2},
		{"alternating success", func(i int, r *m.NodeAccessLog) {
			if i%2 == 0 {
				r.StatusCode = 200
			}
		}, 2, 37},
		{"success before rejections", func(i int, r *m.NodeAccessLog) {
			if i%250 < 125 {
				r.StatusCode = 200
			}
		}, 2, 37},
		{"success after rejections", func(i int, r *m.NodeAccessLog) {
			if i%250 >= 125 {
				r.StatusCode = 200
			}
		}, 2, 37},
		{"one dominant retry", func(i int, r *m.NodeAccessLog) {
			if i%250 < 218 {
				r.Path = "/retry"
			}
		}, 2, 12},
	} {
		t.Run(tt.name, func(t *testing.T) {
			batch := slices.Clone(rows)
			for i := range batch {
				tt.change(i, &batch[i])
			}
			check(batch, tt.episodes, tt.score)
		})
	}
}

func TestScanScoreRefresh(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		st, err := logstore.Active(ctx)
		require.NoError(t, err)
		rows := scanReviewRows()
		ip := netip.MustParseAddr(rows[0].RemoteAddr)
		now := time.Now().UTC()
		require.NoError(t, st.AccessLogs.EnsurePartitions(ctx, rows[0].LoggedAt, now))
		for batch := range slices.Chunk(rows, 50) {
			require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, batch))
		}
		// A completed v2 sweep must not be relabeled or treated as an
		// instruction to replace the built-in group's membership.
		require.NoError(t, conn.Create(&store.AssessmentRow{RemoteAddr: ip.String(), AssessedUs: now.UnixMicro(),
			Observed: len(rows), Eligible: len(rows), Episodes: 2, ScanHits: 2, ModelVersion: "behavior-episodes/v2"}).Error)
		checkpoint := conn.Model(&store.IntelligenceProgress{}).Where("id = 1")
		require.NoError(t, checkpoint.Updates(map[string]any{"backend": dialect, "after_id": len(rows), "refreshed_us": now.UnixMicro()}).Error)
		before, err := RiskIPGroup(ctx)
		require.NoError(t, err)
		check := func(asOf time.Time, version string, score int) {
			t.Helper()
			got, err := ReadReviews(ctx, []netip.Addr{ip}, asOf)
			require.NoError(t, err)
			require.Equal(t, version, got[ip].ModelVersion)
			require.Equal(t, score, got[ip].Score)
			require.Equal(t, 2, got[ip].Episodes)
		}
		more, n, err := AnalyzeNextPage(ctx)
		require.NoError(t, err)
		require.False(t, more)
		require.Zero(t, n)
		check(time.Now(), "behavior-episodes/v2", 2)

		require.NoError(t, conn.Model(&store.IntelligenceProgress{}).Where("id = 1").Update("refreshed_us", now.Add(-reconcileEvery).UnixMicro()).Error)
		more, _, err = AnalyzeNextPage(ctx)
		require.NoError(t, err)
		require.True(t, more)
		more, n, err = AnalyzeNextPage(ctx)
		require.NoError(t, err)
		require.False(t, more)
		require.Equal(t, 1, n)
		check(time.Now(), "behavior-episodes/v5", 87)
		check(now, "behavior-episodes/v2", 2)
		after, err := RiskIPGroup(ctx)
		require.NoError(t, err)
		require.Equal(t, before, after)
	})
}

func TestReviewSensitivePathIntensity(t *testing.T) {
	rows := scanReviewRows()[:192]
	for i := range rows {
		rows[i].StatusCode = 404
		rows[i].Path = []string{"/Citrix/sample", "/mail/owa/test", "/citrix/next", "/owa/index", "/citrix/help", "/owa/home"}[i%6]
	}
	check := func(input []m.NodeAccessLog, want int) {
		t.Helper()
		got, err := scoreRequests(t.Context(), input)
		require.NoError(t, err)
		require.Len(t, got, 1)
		r := review(got[0])
		require.Equal(t, 1, r.Episodes)
		require.Equal(t, want, r.ScanScore)
		require.Equal(t, max(1, want), r.Score)
	}
	// Six canonical paths, two families, 192 failures. The busiest path
	// accounts for 32 observations. Neither success nor duplicate IDs add risk.
	check(rows, 83)
	extra := slices.Clone(rows)
	for i := range extra {
		extra[i].NodeID = "other"
	}
	slices.Reverse(extra)
	check(slices.Concat(extra, rows), 83)
	for i := range extra {
		extra[i].RequestID = fmt.Sprintf("%032x", 1001+i)
		extra[i].StatusCode = 200
	}
	check(slices.Concat(extra, rows), 41)
	for i := range extra {
		extra[i].SiteRouteID, extra[i].SiteReleaseSequence, extra[i].SitePayloadChecksum = 99, 1, strings.Repeat("b", 64)
	}
	check(slices.Concat(extra, rows), 83)
	for i := range extra {
		extra[i].SiteRouteID, extra[i].SiteReleaseSequence, extra[i].SitePayloadChecksum = 0, 0, ""
		extra[i].StatusCode = 0
	}
	check(slices.Concat(extra, rows), 83)
	for _, tc := range []struct {
		name   string
		change func(i int, r *m.NodeAccessLog)
		want   int
	}{
		{"authentication challenges", func(_ int, r *m.NodeAccessLog) { r.StatusCode = 401 }, 0},
		{"unverified history", func(_ int, r *m.NodeAccessLog) { r.ClientIPSource = "" }, 0},
		{"one incidental family", func(i int, r *m.NodeAccessLog) {
			if i > 1 {
				r.Path = fmt.Sprintf("/owa/item%d", i)
			}
		}, 0},
		{"routed forbidden", func(_ int, r *m.NodeAccessLog) {
			r.StatusCode = 403
			r.SiteRouteID = 1
			r.SiteReleaseSequence = 1
			r.SitePayloadChecksum = strings.Repeat("a", 64)
		}, 83},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := slices.Clone(rows)
			for i := range changed {
				tc.change(i, &changed[i])
			}
			check(changed, tc.want)
		})
	}
}

func TestReviewCoverageAndScope(t *testing.T) {
	rows := scanReviewRows()[:13]
	for i := range rows {
		r := &rows[i]
		r.SiteRouteID, r.SiteReleaseSequence, r.SitePayloadChecksum = 5, 2, strings.Repeat("a", 64)
		r.StatusCode = 404
		r.Path = fmt.Sprintf("/catalogue/%d", i)
	}
	check := func(input []m.NodeAccessLog) Review {
		t.Helper()
		got, err := scoreRequests(t.Context(), input)
		require.NoError(t, err)
		require.Len(t, got, 1)
		return review(got[0])
	}
	r := check(slices.Concat(rows, rows))
	require.Equal(t, len(rows), r.Observed)
	require.Equal(t, len(rows), *r.HTTPChecked)
	require.Zero(t, r.HTTPUnknown)
	require.Equal(t, 1, r.HTTPHits)
	require.Zero(t, r.Score)
	require.Zero(t, r.Episodes)
	require.NotNil(t, r.LastHit)
	for i := range rows {
		rows[i].StatusCode = 0
	}
	r = check(slices.Concat(rows, rows))
	require.Zero(t, *r.HTTPChecked)
	require.Equal(t, len(rows), r.HTTPUnknown)
	require.Zero(t, r.Eligible)
	for i := range rows {
		rows[i].StatusCode = 404
	}
	conflict := slices.Clone(rows)
	for i := range conflict {
		conflict[i].SiteReleaseSequence++
	}
	r = check(slices.Concat(rows, conflict))
	require.Zero(t, r.Eligible)
	require.Zero(t, *r.HTTPChecked)
	require.Zero(t, r.HTTPHits)
}

func TestAssessmentBoundaryUsesFrozenSweep(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	rows := scanReviewRows()[:4]
	for i, at := range []time.Time{now.Add(-reviewWindow - time.Microsecond), now.Add(-reviewWindow), now, now.Add(time.Microsecond)} {
		rows[i].LoggedAt = at
		rows[i].StartedAtUnixUs = at.UnixMicro()
	}
	got, err := scoreRequestsAt(t.Context(), rows, now.UnixMicro())
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, 2, got[0].Eligible)
	require.Greater(t, got[0].AssessedUs, now.UnixMicro())
}
