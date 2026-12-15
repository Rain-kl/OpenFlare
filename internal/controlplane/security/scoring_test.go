// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/stretchr/testify/require"
)

func review(r store.AssessmentRow) Review { return reviewAt(r, 0) }

func makeVerifiedLog(id uint64, at time.Time, host, path string, status int, site uint64) m.NodeAccessLog {
	row := m.NodeAccessLog{
		ID:              id,
		RequestID:       fmt.Sprintf("%032x", id),
		NodeID:          "edge-1",
		Host:            host,
		Path:            path,
		StatusCode:      int32(status),
		LoggedAt:        at,
		StartedAtUnixUs: at.UnixMicro(),
		RemoteAddr:      "159.223.230.42",
		PeerAddr:        "159.223.230.42",
		ClientIPSource:  "peer",
		SiteRouteID:     site,
	}
	if site > 0 {
		row.SiteReleaseSequence = 2
		row.SitePayloadChecksum = strings.Repeat("a", 64)
	}
	return row
}

func TestThreatPostureCitrix539UnroutedScanScoresHigh(t *testing.T) {
	base := time.Now().UTC().Add(-20 * time.Minute).Truncate(time.Second)
	paths := []string{
		"/citrix/storeweb/(X(A))/:%E2%80%9D,1)/...",
		"/Citrix/StoreWeb/(X(A))/:%E2%80%9D,1)/...",
		"/ClientWebServic/(X(A))/:%E2%80%9D,1)/...",
		"/mail/owa/(X(A))/:%E2%80%9D,1)%E2%80%9D...",
		"/microsoft-server-activesync/(X(A))/:%E...",
		"/owa/auth/logon.aspx",
		"/ecp/default.aspx",
		"/autodiscover/autodiscover.xml",
		"/powershell",
		"/ews/exchange.asmx",
		"/mapi/nspi/",
	}
	rows := make([]m.NodeAccessLog, 539)
	for i := range rows {
		at := base.Add(time.Duration(i) * 150 * time.Millisecond)
		rows[i] = makeVerifiedLog(uint64(i+1), at, "154.17.25.134", paths[i%len(paths)], http.StatusMisdirectedRequest, 0)
	}

	got, err := scoreRequestsAt(t.Context(), rows, base.Add(2*time.Minute).UnixMicro())
	require.NoError(t, err)
	require.Len(t, got, 1)
	r := review(got[0])
	require.Equal(t, ThreatModelVersion, r.ModelVersion)
	require.Equal(t, 539, r.Observed)
	require.Equal(t, 539, r.Eligible)
	require.GreaterOrEqual(t, r.Score, 75)
	require.False(t, r.MixedTraffic)
	require.NotEmpty(t, r.Signals)
	require.Equal(t, CategoryReconProbing, r.Signals[0].Category)
	require.Equal(t, "T1595", r.Signals[0].Taxonomy)
	require.GreaterOrEqual(t, r.Signals[0].Targets, 9)

	// The observed sequence visits each path 49 times before moving on.
	// Its first three distinct targets take minutes to appear.
	for i := range rows {
		at := base.Add(time.Duration(i) * 1500 * time.Millisecond)
		rows[i] = makeVerifiedLog(uint64(i+1), at, "app.example", paths[i/49], 421, 0)
	}
	delayed := review(mustScoreSingle(t, rows, base.Add(15*time.Minute).UnixMicro()))
	require.Len(t, delayed.Signals, 1)
	require.Equal(t, CategoryReconProbing, delayed.Signals[0].Category)
	require.Equal(t, len(rows), delayed.Signals[0].Events)
	require.Equal(t, 1, delayed.Episodes)
	require.GreaterOrEqual(t, delayed.Score, 75)
}

func TestThreatPostureLongPathsNotDiscarded(t *testing.T) {
	base := time.Now().UTC().Add(-15 * time.Minute).Truncate(time.Second)
	longPrefix := "/" + strings.Repeat("subpath/", 14) // > 110 runes
	rows := make([]m.NodeAccessLog, 20)
	for i := range rows {
		at := base.Add(time.Duration(i) * 300 * time.Millisecond)
		rows[i] = makeVerifiedLog(uint64(i+1), at, "app.example.com", fmt.Sprintf("%starget-%d", longPrefix, i%12), http.StatusNotFound, 7)
	}
	got, err := scoreRequestsAt(t.Context(), rows, base.Add(time.Minute).UnixMicro())
	require.NoError(t, err)
	require.Len(t, got, 1)
	r := review(got[0])
	require.GreaterOrEqual(t, r.Score, 35)
	require.NotEmpty(t, r.Signals)
	require.Equal(t, CategoryReconProbing, r.Signals[0].Category)
}

func TestThreatPosturePositiveMonotonicityAndMixedTraffic(t *testing.T) {
	base := time.Now().UTC().Add(-15 * time.Minute).Truncate(time.Second)
	scan := make([]m.NodeAccessLog, 40)
	for i := range scan {
		at := base.Add(time.Duration(i) * 200 * time.Millisecond)
		scan[i] = makeVerifiedLog(uint64(i+1), at, "shop.example.com", fmt.Sprintf("/probe/%d", i%12), http.StatusNotFound, 9)
	}
	cutoff := base.Add(10 * time.Minute).UnixMicro()
	pureGot, err := scoreRequestsAt(t.Context(), scan, cutoff)
	require.NoError(t, err)
	pure := review(pureGot[0])
	require.GreaterOrEqual(t, pure.Score, 40)
	require.False(t, pure.MixedTraffic)

	mixed := make([]m.NodeAccessLog, 0, len(scan)+200)
	mixed = append(mixed, scan...)
	for i := range 200 {
		at := base.Add(2*time.Minute + time.Duration(i)*200*time.Millisecond)
		mixed = append(mixed, makeVerifiedLog(uint64(1000+i), at, "shop.example.com", fmt.Sprintf("/product/%d", i), http.StatusOK, 9))
	}
	mixedGot, err := scoreRequestsAt(t.Context(), mixed, cutoff)
	require.NoError(t, err)
	res := review(mixedGot[0])
	require.GreaterOrEqual(t, res.Score, pure.Score, "benign traffic must never dilute threat score")
	require.True(t, res.MixedTraffic)
}

func TestThreatPostureAttackBlockDoesNotDoubleCountRecon(t *testing.T) {
	base := time.Now().UTC().Add(-15 * time.Minute).Truncate(time.Second)
	rule := uint32(42)
	rows := make([]m.NodeAccessLog, 12)
	for i := range rows {
		at := base.Add(time.Duration(i) * 200 * time.Millisecond)
		r := makeVerifiedLog(uint64(i+1), at, "api.example.com", fmt.Sprintf("/v1/item/%d", i%8), http.StatusForbidden, 3)
		r.WAFAction = "blocked"
		r.DetectionCount = 1
		r.SecurityEvents = []m.RequestSecurityEvent{{EventID: fmt.Sprintf("%032x", i+100), RuleID: &rule, RuleLevel: "enabled", Reason: "attack_protection"}}
		rows[i] = r
	}
	got, err := scoreRequestsAt(t.Context(), rows, base.Add(2*time.Minute).UnixMicro())
	require.NoError(t, err)
	r := review(got[0])
	require.Len(t, r.Signals, 1)
	require.Equal(t, CategoryAttackBlock, r.Signals[0].Category)
	require.Equal(t, "T1190", r.Signals[0].Taxonomy)
}

func TestThreatPostureClientAbuseAndRateAbuseAndOverlapExclusion(t *testing.T) {
	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	var rows []m.NodeAccessLog
	// 36 single-path 401 errors within 3.6s -> client_abuse (T1110) without recon diversity.
	for i := range 36 {
		at := base.Add(time.Duration(i) * 100 * time.Millisecond)
		rows = append(rows, makeVerifiedLog(uint64(i+1), at, "auth.example.com", "/login", http.StatusUnauthorized, 4))
	}
	// Separate site/host 429 burst -> rate_abuse (T1499).
	for i := range 12 {
		at := base.Add(time.Duration(i) * 250 * time.Millisecond)
		rows = append(rows, makeVerifiedLog(uint64(100+i), at, "rate.example.com", "/submit", http.StatusTooManyRequests, 5))
	}
	got, err := scoreRequestsAt(t.Context(), rows, base.Add(time.Minute).UnixMicro())
	require.NoError(t, err)
	r := review(got[0])
	require.Len(t, r.Signals, 2)
	cats := map[string]RiskSignal{}
	for _, s := range r.Signals {
		cats[s.Category] = s
	}
	require.Contains(t, cats, CategoryClientAbuse)
	require.Equal(t, "T1110", cats[CategoryClientAbuse].Taxonomy)
	require.Contains(t, cats, CategoryRateAbuse)
	require.Equal(t, "T1499", cats[CategoryRateAbuse].Taxonomy)

	// The rate and auth categories decay at different rates. Re-evaluate
	// the synergy threshold, not just the overall integer score.
	later := base.Add(40 * time.Hour).UnixMicro()
	projected := reviewAt(got[0], later)
	replayed := review(mustScoreSingle(t, rows, later))
	require.Equal(t, replayed.Score, projected.Score)
	require.Equal(t, replayed.Signals, projected.Signals)
	require.Less(t, projected.Score, r.Score)

	// Confirm overlap exclusion: on the same (site, host), a recon probing burst
	// of 404s does not also award a client_abuse signal in the same window.
	var overlap []m.NodeAccessLog
	for i := range 35 {
		at := base.Add(time.Duration(i) * 200 * time.Millisecond)
		overlap = append(overlap, makeVerifiedLog(uint64(200+i), at, "scan.example.com", fmt.Sprintf("/admin-%d.php", i%12), http.StatusNotFound, 6))
	}
	ovGot, err := scoreRequestsAt(t.Context(), overlap, base.Add(time.Minute).UnixMicro())
	require.NoError(t, err)
	ov := review(ovGot[0])
	require.Len(t, ov.Signals, 1)
	require.Equal(t, CategoryReconProbing, ov.Signals[0].Category)
}

func TestThreatPostureTimeDecayAndDiversityBonus(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	buildScan := func(end time.Time) []m.NodeAccessLog {
		out := make([]m.NodeAccessLog, 20)
		for i := range out {
			at := end.Add(-time.Duration(20-i) * 200 * time.Millisecond)
			out[i] = makeVerifiedLog(uint64(i+1), at, "edge.example.com", fmt.Sprintf("/p/%d", i%12), http.StatusNotFound, 8)
		}
		return out
	}
	recent := review(mustScoreSingle(t, buildScan(now), now.UnixMicro()))
	aged := review(mustScoreSingle(t, buildScan(now.Add(-72*time.Hour)), now.UnixMicro()))
	require.Greater(t, recent.Score, aged.Score+15)

	// Multi-tactic diversity bonus: adding an attack episode increases total beyond max single category.
	rule := uint32(7)
	combined := append(buildScan(now), func() m.NodeAccessLog {
		r := makeVerifiedLog(999, now.Add(-time.Second), "edge.example.com", "/sql", http.StatusForbidden, 8)
		r.WAFAction = "blocked"
		r.DetectionCount = 1
		r.SecurityEvents = []m.RequestSecurityEvent{{EventID: strings.Repeat("f", 32), RuleID: &rule, RuleLevel: "enabled", Reason: "attack_protection"}}
		return r
	}())
	multi := review(mustScoreSingle(t, combined, now.UnixMicro()))
	require.Greater(t, multi.Score, recent.Score)
	require.Len(t, multi.Signals, 2)
	require.LessOrEqual(t, multi.Score, 100)
}

func mustScoreSingle(t *testing.T, rows []m.NodeAccessLog, cutoffUs int64) store.AssessmentRow {
	t.Helper()
	got, err := scoreRequestsAt(t.Context(), rows, cutoffUs)
	require.NoError(t, err)
	require.Len(t, got, 1)
	return got[0]
}

func TestThreatPostureAttribution(t *testing.T) {
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	burst := func(start, n, status, paths int, site uint64, reason string) []m.NodeAccessLog {
		rows := make([]m.NodeAccessLog, n)
		for i := range rows {
			id := start + i + 1
			path := fmt.Sprintf("/item/%d?q=%d", i%paths, id)
			r := makeVerifiedLog(uint64(id), base.Add(time.Duration(id)*100*time.Millisecond), "app.example.com", path, status, site)
			if reason != "" {
				r.WAFAction = "blocked"
				r.DetectionCount = 1
				r.SecurityEvents = []m.RequestSecurityEvent{{Reason: reason, RuleID: new(uint32(9)), RuleLevel: "enabled"}}
			}
			rows[i] = r
		}
		return rows
	}
	for _, tc := range []struct {
		name string
		rows []m.NodeAccessLog
		want map[string]int
	}{
		{"missing resource retries", burst(0, 60, 404, 1, 1, ""), nil},
		{"wrong host retries", burst(0, 60, 421, 1, 0, ""), nil},
		{"two endpoints retrying", burst(0, 120, 421, 2, 0, ""), nil},
		{"one retry loop with two stray requests", append(burst(0, 29, 421, 1, 0, ""), burst(29, 3, 421, 3, 0, "")...), nil},
		{"three targets below threshold", burst(0, 31, 421, 3, 0, ""), nil},
		{"sustained three targets", burst(0, 32, 421, 3, 0, ""), map[string]int{CategoryReconProbing: 32}},
		{"fast and sustained count once", burst(0, 120, 421, 10, 0, ""), map[string]int{CategoryReconProbing: 120}},
		{"expired session across endpoints", burst(0, 40, 401, 40, 1, ""), nil},
		{"ip group denial", burst(0, 120, 403, 120, 1, "ip_match"), nil},
		{"custom attack response", burst(0, 12, 429, 1, 1, "attack_protection"), map[string]int{CategoryAttackBlock: 12}},
		{"blocked paths cannot seed probing", append(burst(0, 11, 403, 11, 1, "attack_protection"), burst(11, 10, 404, 1, 1, "")...), map[string]int{CategoryAttackBlock: 11}},
		{"independent auth failures during scan", append(burst(0, 12, 404, 12, 1, ""), burst(12, 36, 401, 1, 1, "")...), map[string]int{CategoryReconProbing: 12, CategoryClientAbuse: 36}},
		{"repeated auth failures", burst(0, 36, 401, 1, 1, ""), map[string]int{CategoryClientAbuse: 36}},
		{"auth burst ignores other endpoints", append(burst(0, 36, 401, 1, 1, ""), burst(36, 8, 401, 8, 1, "")...), map[string]int{CategoryClientAbuse: 37}},
		{"ordinary rate limit", burst(0, 12, 429, 1, 1, ""), map[string]int{CategoryRateAbuse: 12}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := review(mustScoreSingle(t, tc.rows, base.Add(time.Minute).UnixMicro()))
			require.Equal(t, len(tc.rows), r.Eligible)
			require.Len(t, r.Signals, len(tc.want))
			for _, sig := range r.Signals {
				require.Equal(t, tc.want[sig.Category], sig.Events)
			}
			if len(tc.want) == 0 {
				require.Zero(t, r.Score)
			}
		})
	}
}

func TestThreatPostureSaturatedScoreDecays(t *testing.T) {
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	rows := make([]m.NodeAccessLog, 300)
	for i := range rows {
		rows[i] = makeVerifiedLog(uint64(i+1), base.Add(time.Duration(i)*time.Millisecond), "app.example.com", fmt.Sprintf("/p/%d", i), 404, 1)
	}
	now := base.Add(time.Minute)
	fresh := mustScoreSingle(t, rows, now.UnixMicro())
	aged := mustScoreSingle(t, rows, now.Add(72*time.Hour).UnixMicro())
	require.Positive(t, fresh.Score)
	require.InDelta(t, float64(fresh.Score)/2, aged.Score, 1)
}
