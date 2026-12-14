// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/stretchr/testify/require"
)

func catalogue(id int, at time.Time) logstore.RequestSignal {
	s := signal(id, at)
	s.AttackRule = false
	s.StatusCode = []int32{400, 403, 404}[id%3]
	s.Path = fmt.Sprintf("/catalogue/%d", id)
	return s
}

func TestHTTPProbeHub(t *testing.T) {
	require.Equal(t, "37ae1c9aded8bf4a198aba5d38a4d651831c2b4dfe3e8a50efd13d2f2d78209e", fmt.Sprintf("%x", sha256.Sum256([]byte(httpScenario))))
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	rows := make([]logstore.RequestSignal, 11)
	for i := range rows {
		rows[i] = catalogue(i+1, start.Add(time.Duration(i)*time.Millisecond))
		if i%2 == 0 {
			rows[i].NodeID = "another-edge"
		}
	}
	run := func(input []logstore.RequestSignal) []Evidence {
		t.Helper()
		var out []Evidence
		require.NoError(t, Replay(t.Context(), input, func(e Evidence) { out = append(out, e) }))
		return out
	}
	first := run(slices.Clone(rows))
	require.Len(t, first, 1)
	hit := first[0]
	require.Equal(t, HTTPProbe, hit.Scenario)
	require.Equal(t, probeVersion, hit.Version)
	require.EqualValues(t, 11, hit.Count)
	require.Equal(t, start, hit.StartedAt)
	require.Equal(t, start.Add(10*time.Millisecond), hit.EndedAt)
	require.NotEmpty(t, hit.ID)
	require.Contains(t, hit.RequestIDs, rows[10].RequestID)
	require.NotContains(t, fmt.Sprint(hit), "/catalogue/")
	reversed := slices.Clone(rows)
	slices.Reverse(reversed)
	require.Equal(t, first, run(reversed))

	// Both unrouted hosts and long (>100 char) probe paths must remain inspectable.
	unrouted := slices.Clone(rows)
	for i := range unrouted {
		unrouted[i].SiteRouteID = 0
		unrouted[i].Path = "/citrix/storeweb/" + strings.Repeat("x", 110) + fmt.Sprintf("/%d", i)
	}
	require.Len(t, run(unrouted), 1)

	for name, change := range map[string]func(*logstore.RequestSignal){
		"other publication":    func(s *logstore.RequestSignal) { s.SiteRouteID++ },
		"other host":           func(s *logstore.RequestSignal) { s.Host = "mirror.invalid" },
		"unavailable response": func(s *logstore.RequestSignal) { s.StatusCode = 0 },
		"success":              func(s *logstore.RequestSignal) { s.StatusCode = 200 },
		"different status":     func(s *logstore.RequestSignal) { s.StatusCode = 421 },
		"unchanged path":       func(s *logstore.RequestSignal) { s.Path = rows[0].Path },
		"static extension":     func(s *logstore.RequestSignal) { s.Path += ".Js" },
		"empty path":           func(s *logstore.RequestSignal) { s.Path = "" },
		"old request":          func(s *logstore.RequestSignal) { s.StartedAtUnixUs = start.Add(-time.Hour).UnixMicro() },
	} {
		t.Run(name, func(t *testing.T) {
			changed := slices.Clone(rows)
			change(&changed[10])
			require.Empty(t, run(changed))
		})
	}
	var rounds []logstore.RequestSignal
	for j, gap := range []time.Duration{0, time.Minute, 5*time.Minute + time.Second} {
		for i := range rows {
			rounds = append(rounds, catalogue(1+i+j*len(rows), start.Add(gap+time.Duration(i)*time.Millisecond)))
		}
	}
	got := run(rounds)
	require.Len(t, got, 2)
	require.Equal(t, first[0].ID, got[0].ID)
	require.Equal(t, start.Add(5*time.Minute+time.Second+10*time.Millisecond), got[1].EndedAt)
}

func TestFailedProbeNeverReportsReady(t *testing.T) {
	_, err := loadScenarios([]scenarioSpec{{
		body:    strings.Replace(httpScenario, "evt.Meta.http_path", "evt.Meta.other", 1),
		version: probeVersion,
	}}, func(Evidence) { t.Fatal("invalid definition") })
	require.Error(t, err)
	t.Setenv("TMPDIR", t.TempDir()+"/missing")
	ready := false
	err = Run(t.Context(), logstore.NewRequestSignals(1), func(Evidence) { t.Fatal("invalid startup evidence") }, func() { ready = true })
	require.Error(t, err)
	require.False(t, ready)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, Replay(ctx, []logstore.RequestSignal{catalogue(1, time.Now())}, func(Evidence) { t.Fatal("cancelled replay") }), context.Canceled)
}

func TestReplayIgnoresOtherActiveScopes(t *testing.T) {
	start := time.Now().UTC().Add(-20 * time.Minute)
	var rows []logstore.RequestSignal
	for i := range 11 {
		s := catalogue(i+1, start.Add(time.Duration(i)*500*time.Millisecond))
		rows = append(rows, s)
	}
	for i := range maxBuckets + 1 {
		s := signal(i+100, start.Add(2*time.Second))
		s.AttackRule, s.StatusCode = false, 404
		s.Path = fmt.Sprintf("/noise/%d", i)
		s.Host = fmt.Sprintf("catalogue%d.invalid", i)
		rows = append(rows, s)
	}
	var out []Evidence
	require.NoError(t, Replay(t.Context(), rows, func(e Evidence) { out = append(out, e) }))
	require.Len(t, out, 1)
	require.Equal(t, HTTPProbe, out[0].Scenario)
	require.Equal(t, "example.org", out[0].Host)
}
