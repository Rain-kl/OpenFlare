// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/stretchr/testify/require"
)

func TestReplayFanOutAndIsolation(t *testing.T) {
	start := time.Now().UTC().Add(-time.Hour)
	var rows []logstore.RequestSignal
	for i := 1; i <= 11; i++ {
		s := signal(i, start.Add(time.Duration(i)*time.Millisecond))
		s.Path = []string{"/.env", "/admin/config.php"}[i%2]
		s.StatusCode = 403
		rows = append(rows, s)
	}
	run := func() map[string][]string {
		out := make(map[string][]string)
		require.NoError(t, Replay(t.Context(), rows, func(e Evidence) {
			require.NotEmpty(t, e.ID)
			out[e.Scenario] = append(out[e.Scenario], e.ID)
		}))
		return out
	}
	first := run()
	require.Len(t, first[ScanScenario], 1)
	require.Len(t, first[attackSeries], 2)
	require.Equal(t, first, run())
	for i := range rows {
		rows[i].AttackRule = false
		rows[i].StatusCode = 429
	}
	require.Len(t, run()[rateSeries], 1)
	for i := range rows {
		rows[i].SiteRouteID = 0
	}
	require.Empty(t, run())
}

func TestPipelineConcurrentEngines(t *testing.T) {
	var rows []logstore.RequestSignal
	start := time.Now().Add(-time.Minute)
	for i := 1; i <= 10; i++ {
		rows = append(rows, signal(i, start.Add(time.Duration(i)*time.Millisecond)))
	}
	var ready bool
	finished := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var live, history []string
	go func() {
		finished <- detect(ctx, func(ctx context.Context, push func(logstore.RequestSignal)) error {
			for _, s := range rows {
				push(s)
			}
			return ctx.Err()
		}, func(e Evidence) { live = append(live, e.ID) }, strategies(func() { ready = true }, func() {})...)
	}()
	require.NoError(t, Replay(ctx, rows, func(e Evidence) { history = append(history, e.ID) }))
	require.NoError(t, <-finished)
	require.True(t, ready)
	require.Len(t, history, 2)
	require.Equal(t, history, live)
}

func TestScanWindows(t *testing.T) {
	base := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name          string
		paths, status int
		spacing       time.Duration
		want          int
	}{
		{"421 multiple paths", 11, 421, time.Second, 1},
		{"ordinary retries", 1, 421, time.Second, 0},
		{"unrelated broken links", 11, 404, time.Second, 0},
		{"ordinary requests", 11, 200, time.Second, 0},
		{"slow", 11, 421, time.Minute, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rows []logstore.RequestSignal
			for i := 1; i <= 60; i++ {
				s := signal(i, base.Add(time.Duration(i)*tc.spacing))
				s.SiteRouteID = 0
				s.AttackRule = false
				s.StatusCode = int32(tc.status)
				s.Path = fmt.Sprintf("/test/%d", i%tc.paths)
				rows = append(rows, s)
			}
			check := func(want int) {
				var out []Evidence
				require.NoError(t, Replay(t.Context(), rows, func(e Evidence) { out = append(out, e) }))
				require.Len(t, out, want)
				if want > 0 {
					require.Equal(t, ScanScenario, out[0].Scenario)
					require.Len(t, out[0].RequestIDs, 16)
				}
			}
			check(tc.want)
			for i := range rows {
				if i%2 == 0 {
					rows[i].Host = "other.example"
				}
			}
			check(0)
		})
	}
}

type failingDetector struct{}

func (failingDetector) Accept(logstore.RequestSignal) bool { return true }
func (failingDetector) Run(context.Context, <-chan logstore.RequestSignal, func(Evidence)) error {
	return errors.New("failed detector")
}
func TestPipelineCancelsProducer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := detect(ctx, func(ctx context.Context, push func(logstore.RequestSignal)) error {
		for ctx.Err() == nil {
			push(logstore.RequestSignal{})
		}
		return ctx.Err()
	}, func(Evidence) {}, failingDetector{}, defaultScan())
	require.EqualError(t, err, "failed detector")
}

func TestRecurringScanPairs(t *testing.T) {
	base := time.Now().UTC().Add(-36 * time.Hour)
	pairs := func(n int, spacing time.Duration) []logstore.RequestSignal {
		var rows []logstore.RequestSignal
		for i := range n {
			first, second := "/", "/.env"
			if i%2 == 1 {
				first, second = second, first
			}
			for j, path := range []string{first, second} {
				s := signal(2*i+j+1, base.Add(time.Duration(i)*spacing+time.Duration(j)*time.Second))
				s.AttackRule, s.StatusCode, s.Path = false, 404, path
				rows = append(rows, s)
			}
		}
		return rows
	}
	run := func(rows []logstore.RequestSignal) []Evidence {
		t.Helper()
		var out []Evidence
		require.NoError(t, Replay(t.Context(), rows, func(e Evidence) { out = append(out, e) }))
		return out
	}
	rows := pairs(10, time.Hour)
	hits := run(rows)
	require.Len(t, hits, 1)
	require.Equal(t, ScanScenario, hits[0].Scenario)
	require.Equal(t, "1.1", hits[0].Version)
	require.NotEmpty(t, hits[0].ID)
	require.EqualValues(t, 12, hits[0].Count)
	require.Len(t, hits[0].RequestIDs, 12)
	for i, id := range hits[0].RequestIDs {
		require.Equal(t, rows[i].RequestID, id)
	}
	require.Equal(t, 50, ScanPeaks(rows, hits)[rows[0].IP])
	require.Equal(t, hits, run(rows))
	require.Empty(t, run(rows[:10]))
	require.Empty(t, run(pairs(10, time.Second)))
	require.Empty(t, run(pairs(6, 5*time.Hour)))
	for _, tc := range []struct {
		name   string
		change func(*logstore.RequestSignal)
	}{
		{"successful home page", func(s *logstore.RequestSignal) { s.StatusCode = 200 }},
		{"ordinary missing links", func(s *logstore.RequestSignal) { s.Path = "/help" }},
		{"one repeated path", func(s *logstore.RequestSignal) { s.Path = "/.env" }},
		{"authentication", func(s *logstore.RequestSignal) { s.StatusCode = 401 }},
		{"another host", func(s *logstore.RequestSignal) { s.Host = "another.example" }},
		{"another site", func(s *logstore.RequestSignal) { s.SiteRouteID++ }},
		{"missing identity", func(s *logstore.RequestSignal) { s.LegacyID = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := pairs(10, time.Hour)
			for i := range changed {
				if changed[i].Path == "/" {
					tc.change(&changed[i])
				}
			}
			require.Empty(t, run(changed))
		})
	}
}
