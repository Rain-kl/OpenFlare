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
		require.Greater(t, v[ip].Score, 35)
		require.Equal(t, ThreatModelVersion, v[ip].ModelVersion)
		require.Equal(t, 2, v[ip].Episodes)
		require.Len(t, v[ip].Signals, 1)
		require.Equal(t, CategoryAttackBlock, v[ip].Signals[0].Category)
		require.Equal(t, 2, v[ip].Signals[0].Events)
		require.Equal(t, 1, v[ip.Next()].Eligible)
		require.Zero(t, v[ip.Next()].Score)
		require.Zero(t, v[ip.Next().Next()].Eligible)
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{hit(5, 4)}))
		step(true)
		step(false)
		updated := read(time.Now())[ip]
		require.Greater(t, updated.Score, 35)
		require.Equal(t, 1, updated.Episodes)
		require.Equal(t, 3, updated.Signals[0].Events)
		require.Greater(t, read(asOf)[ip].Score, 35)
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
	rows := make([]m.NodeAccessLog, 12)
	for i := range rows {
		at := start.Add(time.Duration(i) * time.Millisecond)
		rows[i] = m.NodeAccessLog{ID: uint64(i + 1), NodeID: "edge", RemoteAddr: "192.0.2.42", Host: "test.example", SiteRouteID: 5, SiteReleaseSequence: 2, SitePayloadChecksum: strings.Repeat("a", 64), RequestID: fmt.Sprintf("%032x", i+1), LoggedAt: at, StartedAtUnixUs: at.UnixMicro(), ClientIPSource: "peer", StatusCode: 403, Path: fmt.Sprintf("/probe-%d?debug=1", i)}
	}
	check := func(wantCat string, minScore int) {
		t.Helper()
		got, err := scoreRequests(t.Context(), rows)
		require.NoError(t, err)
		require.Len(t, got, 1)
		r := review(got[0])
		if wantCat == "" {
			require.Empty(t, r.Signals)
			require.Zero(t, r.Score)
			return
		}
		require.GreaterOrEqual(t, r.Score, minScore)
		require.NotEmpty(t, r.Signals)
		require.Equal(t, wantCat, r.Signals[0].Category)
	}
	check(CategoryReconProbing, 20)
	rule := uint32(9)
	for i := range rows {
		rows[i].WAFAction = "blocked"
		rows[i].DetectionCount = 1
		rows[i].SecurityEvents = []m.RequestSecurityEvent{{RuleID: &rule, RuleLevel: "enabled", Reason: "attack_protection"}}
	}
	gotAttack, err := scoreRequests(t.Context(), rows)
	require.NoError(t, err)
	require.Len(t, review(gotAttack[0]).Signals, 1)
	require.Equal(t, CategoryAttackBlock, review(gotAttack[0]).Signals[0].Category)

	for i := range rows {
		rows[i].WAFAction = ""
		rows[i].DetectionCount = 0
		rows[i].SecurityEvents = nil
		rows[i].StatusCode = 429
	}
	check(CategoryRateAbuse, 20)

	for i := range rows {
		rows[i].StatusCode = 421
		rows[i].SiteRouteID = 0
		rows[i].SiteReleaseSequence = 0
		rows[i].SitePayloadChecksum = ""
		rows[i].Path = fmt.Sprintf("/.env?request=%d", i)
	}
	check("", 0)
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

func TestThreatPostureMultiEpisodeProbing(t *testing.T) {
	rows := scanReviewRows()
	check := func(input []m.NodeAccessLog, episodes, minScore int) {
		t.Helper()
		got, err := scoreRequests(t.Context(), input)
		require.NoError(t, err)
		require.Len(t, got, 1)
		r := review(got[0])
		require.Equal(t, episodes, r.Episodes)
		require.GreaterOrEqual(t, r.Score, minScore)
	}
	check(rows, 2, 70)
	duplicate := slices.Clone(rows)
	slices.Reverse(duplicate)
	for i := range duplicate {
		duplicate[i].NodeID = "another"
	}
	check(append(duplicate, rows...), 2, 70)
	for _, tt := range []struct {
		name            string
		change          func(int, *m.NodeAccessLog)
		episodes, score int
	}{
		{"normal", func(_ int, r *m.NodeAccessLog) { r.StatusCode = 200 }, 0, 0},
		{"multi-path 404 probing", func(_ int, r *m.NodeAccessLog) { r.StatusCode = 404 }, 2, 70},
		{"single broken link", func(_ int, r *m.NodeAccessLog) {
			r.StatusCode = 404
			r.Path = "/missing"
		}, 0, 0},
		{"same path query noise", func(i int, r *m.NodeAccessLog) { r.Path = fmt.Sprintf("/items?q=%d", i) }, 0, 0},
		{"host isolation", func(i int, r *m.NodeAccessLog) { r.Host = fmt.Sprintf("%d.demo.example", i%100) }, 0, 0},
		{"routed 421 is not an authentication failure", func(_ int, r *m.NodeAccessLog) {
			r.SiteRouteID = 1
			r.SiteReleaseSequence = 1
			r.SitePayloadChecksum = strings.Repeat("a", 64)
		}, 0, 0},
		{"mixed benign never lowers below zero", func(i int, r *m.NodeAccessLog) {
			if i%2 == 0 {
				r.StatusCode = 200
			}
		}, 2, 60},
	} {
		t.Run(tt.name, func(t *testing.T) {
			batch := slices.Clone(rows)
			for i := range batch {
				tt.change(i, &batch[i])
			}
			got, err := scoreRequests(t.Context(), batch)
			require.NoError(t, err)
			require.Len(t, got, 1)
			r := review(got[0])
			require.Equal(t, tt.episodes, r.Episodes)
			if tt.score == 0 {
				require.Zero(t, r.Score)
			} else {
				require.GreaterOrEqual(t, r.Score, tt.score)
			}
		})
	}
}

func TestReconcileRefreshThreatPosture(t *testing.T) {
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
		require.NoError(t, conn.Create(&store.AssessmentRow{
			RemoteAddr: ip.String(), AssessedUs: now.UnixMicro(), Score: 2,
			Observed: len(rows), Eligible: len(rows), Episodes: 2, ModelVersion: "behavior-episodes/v2", SignalsJSON: "[]",
		}).Error)
		// Policy-generated denials must not keep a previously high-scoring
		// address in the next risk group snapshot.
		denied := ip.Next()
		blocks := make([]m.NodeAccessLog, 120)
		for i := range blocks {
			r := makeVerifiedLog(uint64(len(rows)+i+1), rows[i].LoggedAt, "demo.example", fmt.Sprintf("/p/%d", i), 403, 1)
			r.RemoteAddr, r.PeerAddr, r.WAFAction = denied.String(), denied.String(), "blocked"
			blocks[i] = r
		}
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, blocks))
		require.NoError(t, conn.Create(&store.AssessmentRow{
			RemoteAddr: denied.String(), AssessedUs: now.UnixMicro(), Score: 71,
			Observed: len(blocks), Eligible: len(blocks), Episodes: 1, ModelVersion: "threat-posture/v1", SignalsJSON: "[]",
		}).Error)
		checkpoint := conn.Model(&store.IntelligenceProgress{}).Where("id = 1")
		require.NoError(t, checkpoint.Updates(map[string]any{"backend": dialect, "after_id": len(rows) + len(blocks), "refreshed_us": now.UnixMicro()}).Error)
		before, err := RiskIPGroup(ctx)
		require.NoError(t, err)
		check := func(asOf time.Time, version string, minScore int) {
			t.Helper()
			got, err := ReadReviews(ctx, []netip.Addr{ip}, asOf)
			require.NoError(t, err)
			require.Equal(t, version, got[ip].ModelVersion)
			require.GreaterOrEqual(t, got[ip].Score, minScore)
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
		require.Equal(t, 2, n)
		check(time.Now(), ThreatModelVersion, 70)
		check(now, "behavior-episodes/v2", 2)
		for at, want := range map[time.Time]netip.Addr{now: denied, time.Now(): ip} {
			high, err := ListScoredReviewsAbove(ctx, 70, at)
			require.NoError(t, err)
			require.Len(t, high, 1)
			require.Equal(t, want.String(), high[0].IP)
		}
		// No worker runs between these reads. The score at the requested
		// cutoff must agree with a full replay, including group membership.
		later := now.Add(72 * time.Hour)
		future, err := ReadReviews(ctx, []netip.Addr{ip}, later)
		require.NoError(t, err)
		replayed := mustScoreSingle(t, rows, later.UnixMicro())
		require.Equal(t, replayed.Score, future[ip].Score)
		require.Equal(t, review(replayed).Signals, future[ip].Signals)
		high, err := ListScoredReviewsAbove(ctx, 50, later)
		require.NoError(t, err)
		require.Empty(t, high)
		check(time.Now(), ThreatModelVersion, 70)
		after, err := RiskIPGroup(ctx)
		require.NoError(t, err)
		require.Equal(t, before, after)
	})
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
	require.Equal(t, len(rows), r.Eligible)
	require.Equal(t, 1, r.Episodes)
	require.GreaterOrEqual(t, r.Score, 30)
	require.NotNil(t, r.LastHit)
	for i := range rows {
		rows[i].StatusCode = 0
	}
	r = check(slices.Concat(rows, rows))
	require.Zero(t, r.Eligible)
	require.Zero(t, r.Score)
	for i := range rows {
		rows[i].StatusCode = 404
	}
	conflict := slices.Clone(rows)
	for i := range conflict {
		conflict[i].SiteReleaseSequence++
	}
	r = check(slices.Concat(rows, conflict))
	require.Zero(t, r.Eligible)
	require.Zero(t, r.Score)
}

func TestIntelligenceAnalysisControlAndLease(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		st, err := logstore.Active(ctx)
		require.NoError(t, err)
		base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		require.NoError(t, st.AccessLogs.EnsurePartitions(ctx, base, time.Now()))
		var logs []m.NodeAccessLog
		for i := range 2 {
			at := base.Add(time.Duration(i) * time.Second)
			ip := fmt.Sprintf("192.0.2.%d", 20+i)
			logs = append(logs, m.NodeAccessLog{
				ID: uint64(i + 1), NodeID: "edge", Host: "ctrl.example",
				LoggedAt: at, StartedAtUnixUs: at.UnixMicro(),
				RemoteAddr: ip, PeerAddr: ip, ClientIPSource: "peer",
				StatusCode: 404, Path: "/x",
			})
		}
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, logs))

		// Idle -> RequestReplay succeeds, duplicate rejected while queued.
		ok, err := RequestReplay(ctx)
		require.NoError(t, err)
		require.True(t, ok)
		ok, err = RequestReplay(ctx)
		require.NoError(t, err)
		require.False(t, ok)

		// Single-active lease acquisition and mutual exclusion.
		ok, err = AcquireAnalysisLease(ctx, "worker-a", time.Minute)
		require.NoError(t, err)
		require.True(t, ok)
		ok, err = AcquireAnalysisLease(ctx, "worker-b", time.Minute)
		require.NoError(t, err)
		require.False(t, ok)

		// Page 1 opens sweep (ThroughID > 0, ElapsedUs = 0, StartedUs anchored).
		more, consumed, committed, err := AnalyzeNextPageWithLease(ctx, "worker-a")
		require.NoError(t, err)
		require.True(t, more)
		require.Zero(t, consumed)
		require.True(t, committed)
		pOpen, err := store.LoadProgress(ctx)
		require.NoError(t, err)
		require.Greater(t, pOpen.ThroughID, uint64(0))
		require.Greater(t, pOpen.StartedUs, int64(0))
		require.Zero(t, pOpen.ElapsedUs)

		// Pause bumps revision, retains breakpoints, clears lease, blocks stale commit.
		require.NoError(t, conn.Model(&store.IntelligenceProgress{}).Where("id = 1").Update("elapsed_us", 15000).Error)
		pSnapshot, err := store.LoadProgress(ctx)
		require.NoError(t, err)
		paused, err := PauseAnalysis(ctx)
		require.NoError(t, err)
		require.True(t, paused)
		pPaused, err := store.LoadProgress(ctx)
		require.NoError(t, err)
		require.True(t, pPaused.Paused)
		require.Empty(t, pPaused.LeaseToken)
		require.Equal(t, pSnapshot.Revision+1, pPaused.Revision)
		require.Equal(t, pSnapshot.StartedUs, pPaused.StartedUs)
		require.EqualValues(t, 15000, pPaused.ElapsedUs)

		// Stale in-flight worker fenced by bumped revision / paused flag.
		pSnapshot.LastIP = "192.0.2.20"
		pSnapshot.Processed = 1
		committed, err = store.PublishAssessments(ctx, pSnapshot, nil, 0, "worker-a")
		require.NoError(t, err)
		require.False(t, committed)

		// Idle pause wait does not mutate StartedUs or ElapsedUs; Resume restores execution.
		resumed, err := ResumeAnalysis(ctx)
		require.NoError(t, err)
		require.True(t, resumed)
		ok, err = AcquireAnalysisLease(ctx, "worker-c", time.Minute)
		require.NoError(t, err)
		require.True(t, ok)
		more, consumed, committed, err = AnalyzeNextPageWithLease(ctx, "worker-c")
		require.NoError(t, err)
		require.False(t, more)
		require.Equal(t, 2, consumed)
		require.True(t, committed)
		pDone, err := ReadProgress(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, pDone.Processed)
		require.Greater(t, pDone.ElapsedUs, int64(15000))
		pDoneRaw, err := store.LoadProgress(ctx)
		require.NoError(t, err)
		require.Equal(t, pOpen.StartedUs, pDoneRaw.StartedUs)

		// Pause -> RequestReplay allowed directly and resets elapsed_us & last_error.
		errMsg := "transient error"
		require.NoError(t, ReleaseAnalysisLease(ctx, "worker-c", &errMsg))
		_, err = PauseAnalysis(ctx)
		require.NoError(t, err)
		replayed, err := RequestReplay(ctx)
		require.NoError(t, err)
		require.True(t, replayed)
		pReplay, err := store.LoadProgress(ctx)
		require.NoError(t, err)
		require.False(t, pReplay.Paused)
		require.True(t, pReplay.Replaying)
		require.Zero(t, pReplay.ElapsedUs)
		require.Empty(t, pReplay.LastError)
	})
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
