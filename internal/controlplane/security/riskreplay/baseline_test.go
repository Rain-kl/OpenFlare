// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package riskreplay

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func experiment() Plan {
	return Plan{Deployment: "lab", AsOf: time.Date(2026, 1, 5, 1, 0, 0, 0, time.UTC).UnixMicro(), Gap: (5 * time.Minute).Microseconds(), Window: (72 * time.Hour).Microseconds()}
}
func example(i int, ago time.Duration) Fact {
	p := experiment()
	t := p.AsOf - ago.Microseconds()
	return Fact{Deployment: p.Deployment, RequestID: fmt.Sprintf("%032x", i), Site: 2, CanonicalHost: "Demo.Example.", IP: netip.MustParseAddr("192.0.2.10"), Origin: "peer", Started: t, Available: t, Kind: primaryRule, Version: "local-v2"}
}

func TestRecurrentEpisodesAndReplay(t *testing.T) {
	p := experiment()
	var rows []Fact
	for day := 0; day < 3; day++ {
		for minute := 0; minute < 5; minute++ {
			f := example(len(rows)+1, time.Duration(day)*24*time.Hour+time.Duration(minute)*time.Minute)
			rows = append(rows, f)
		}
	}
	alias := rows[0]
	alias.IP = netip.MustParseAddr("::ffff:192.0.2.10")
	alias.CanonicalHost = "demo.example"
	hit := alias
	hit.Kind, hit.EvidenceID, hit.Version = repeatedRule, strings.Repeat("a", 64), "1.0"
	benign := example(16, time.Minute)
	benign.Kind = "ordinary"
	other := benign
	other.RequestID, other.IP = fmt.Sprintf("%032x", 17), netip.MustParseAddr("2001:db8::5")
	status := other
	status.Kind, status.EvidenceID = rate, strings.Repeat("b", 64)
	rows = append(rows, alias, hit, benign, other, status)
	first, err := Build(p, rows)
	require.NoError(t, err)
	require.Len(t, first.Ranking, 2)
	require.Equal(t, 3, first.Ranking[0].Episodes)
	require.Equal(t, 16, first.Ranking[0].Requests)
	require.Zero(t, first.Ranking[1].Episodes)
	require.Len(t, first.Episodes, 3)
	require.Len(t, first.Episodes[2].Links, 5)
	require.Equal(t, hit.EvidenceID, first.Episodes[2].Links[4].EvidenceID)
	require.Equal(t, 1, first.Quality.Duplicates)
	slices.Reverse(rows)
	replay, err := Build(p, rows)
	require.NoError(t, err)
	require.Equal(t, first, replay)
	p.AsOf += p.Window
	idle, err := Build(p, rows)
	require.NoError(t, err)
	require.Empty(t, idle.Ranking)
}

func TestLateBridgeReplacesTwoEpisodesAndKeepsHistoricalView(t *testing.T) {
	p := experiment()
	a, b, bridge := example(1, 10*time.Minute), example(2, 5*time.Minute), example(3, 8*time.Minute)
	bridge.Available = p.AsOf + 1
	other := example(4, 8*time.Minute)
	other.Site = 4
	rows := []Fact{bridge, b, a, other}
	old, err := Build(p, rows)
	require.NoError(t, err)
	require.Equal(t, 3, old.Ranking[0].Episodes)
	after := p
	after.AsOf++
	latest, err := Build(after, rows)
	require.NoError(t, err)
	require.Equal(t, 2, latest.Ranking[0].Episodes)
	require.Len(t, latest.Episodes[0].Links, 3)
	unchanged, err := Build(p, rows)
	require.NoError(t, err)
	require.Equal(t, old, unchanged)
}

func TestUnknownScopeAndConflictDoNotBecomeNegativeFindings(t *testing.T) {
	p := experiment()
	a := example(1, time.Minute)
	b := a
	b.Site = 8
	missing, untrusted, legacy, partial := example(2, time.Minute), example(3, time.Minute), example(4, time.Minute), example(5, time.Minute)
	missing.Available = 0
	untrusted.Origin = "forwarded"
	legacy.RequestID = ""
	partial.Kind = "incomplete"
	r, err := Build(p, []Fact{a, b, missing, untrusted, legacy, partial})
	require.NoError(t, err)
	require.Equal(t, Quality{Conflicts: 1, MissingTime: 1, InvalidScope: 1, MissingID: 1, Incomplete: 1}, r.Quality)
	require.Equal(t, 1, r.Ranking[0].Requests)
	require.Empty(t, r.Episodes)
	b.Deployment = "other"
	_, err = Build(p, []Fact{a, b})
	require.Error(t, err)
	_, err = Build(Plan{}, []Fact{a})
	require.Error(t, err)
}

func TestReviewedSampleOnly(t *testing.T) {
	p := experiment()
	var rows []Fact
	for i := range 6 {
		row := example(i+1, time.Duration(i)*time.Second)
		row.IP = netip.MustParseAddr(fmt.Sprintf("192.0.2.%d", i+1))
		rows = append(rows, row)
	}
	r, err := Build(p, rows)
	require.NoError(t, err)
	s := Study{Deployment: p.Deployment, AsOf: p.AsOf, ReviewBudget: 3, Horizon: 100, ReviewedAt: p.AsOf + 100}
	for i, row := range rows {
		l := Label{IP: row.IP, Independent: true, Visible: true, Outcome: "verified_normal"}
		if i%3 == 0 {
			l.Outcome = "new_episode"
			l.NewEpisodeStart = p.AsOf + 1
		}
		s.Labels = append(s.Labels, l)
	}
	s.Labels[2].Outcome = "new_episode"
	s.Labels[2].NewEpisodeStart = p.AsOf
	s.Labels[5].Independent = false
	m, err := r.Evaluate(s)
	require.NoError(t, err)
	require.Equal(t, []int{1, 1, 1, 1, 1, 1}, []int{m.TP, m.FP, m.FN, m.TN, m.UnknownSelected, m.UnknownOther})
	require.InDelta(t, 0.5, *m.Precision, 1e-8)
	s.ReviewedAt--
	m, err = r.Evaluate(s)
	require.NoError(t, err)
	require.Nil(t, m.Precision)
	require.Nil(t, m.Recall)
	require.Nil(t, m.FalsePositiveRate)
	s.AsOf++
	_, err = r.Evaluate(s)
	require.Error(t, err)
}
