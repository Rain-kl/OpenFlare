// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
		s.Path = fmt.Sprintf("/probe/%d", i)
		s.StatusCode = 403
		rows = append(rows, s)
	}
	run := func(input []logstore.RequestSignal) map[string][]string {
		out := make(map[string][]string)
		require.NoError(t, Replay(t.Context(), input, func(e Evidence) {
			require.NotEmpty(t, e.ID)
			out[e.Scenario] = append(out[e.Scenario], e.ID)
		}))
		return out
	}
	first := run(rows)
	require.Len(t, first[HTTPProbe], 1)
	require.Len(t, first[AttackRuleBurst], 1)
	require.Equal(t, first, run(rows))

	for i := range rows {
		rows[i].AttackRule = false
		rows[i].StatusCode = 429
		rows[i].Path = ""
	}
	require.Len(t, run(rows)[RateLimitBurst], 1)

	// Unrouted 429 is never scored as a published site rate-limit burst.
	for i := range rows {
		rows[i].SiteRouteID = 0
	}
	require.Empty(t, run(rows))

	// Unrouted multi-path 421 triggers UnroutedProbing at 8+ distinct paths.
	for i := range rows {
		rows[i].StatusCode = 421
		rows[i].Path = fmt.Sprintf("/unrouted/%d", i)
	}
	require.Len(t, run(rows)[UnroutedProbing], 1)
}

func TestPipelineConcurrentEngines(t *testing.T) {
	var rows []logstore.RequestSignal
	start := time.Now().Add(-time.Minute)
	for i := 1; i <= 10; i++ {
		rows = append(rows, signal(i, start.Add(time.Duration(i)*time.Millisecond)))
	}
	// Separate a second burst beyond blackhole cooldown so both bursts emit.
	for i := 11; i <= 15; i++ {
		rows = append(rows, signal(i, start.Add(6*time.Minute+time.Duration(i)*time.Millisecond)))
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

func TestProbingAndClientBurstScenarios(t *testing.T) {
	base := time.Now().UTC().Add(-2 * time.Hour)
	for _, tc := range []struct {
		name         string
		siteRouteID  uint64
		count, paths int
		status       int32
		prefix, ext  string
		spacing      time.Duration
		wantScenario string
	}{
		{"unrouted 421 multi-path long urls", 0, 60, 11, 421, "/citrix/" + strings.Repeat("p", 110) + "/", "", 50 * time.Millisecond, UnroutedProbing},
		{"unrouted 421 case variants collapse", 0, 60, 1, 421, "/Citrix/StoreWeb", "", 50 * time.Millisecond, ClientErrorBurst},
		{"routed 421 skips unrouted-probing", 5, 11, 11, 421, "/probe/", "", 50 * time.Millisecond, ""},
		{"concentrated 401 credential brute-force", 5, 40, 1, 401, "/login", "", 50 * time.Millisecond, ClientErrorBurst},
		{"static asset 404 ignored", 5, 40, 20, 404, "/assets/img-", ".png", 50 * time.Millisecond, ""},
		{"slow 421 leaks away", 0, 60, 11, 421, "/slow/", "", time.Minute, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rows []logstore.RequestSignal
			for i := 1; i <= tc.count; i++ {
				s := signal(i, base.Add(time.Duration(i)*tc.spacing))
				s.SiteRouteID = tc.siteRouteID
				s.AttackRule = false
				s.StatusCode = tc.status
				p := fmt.Sprintf("%s%d%s", tc.prefix, i%tc.paths, tc.ext)
				if tc.paths == 1 && i%2 == 0 && tc.prefix == "/Citrix/StoreWeb" {
					p = strings.ToLower(p)
				}
				s.Path = p
				rows = append(rows, s)
			}
			var got []string
			require.NoError(t, Replay(t.Context(), rows, func(e Evidence) {
				got = append(got, e.Scenario)
			}))
			if tc.wantScenario == "" {
				require.Empty(t, got)
			} else {
				require.Contains(t, got, tc.wantScenario)
			}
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
	}, func(Evidence) {}, failingDetector{}, crowdSec{probing: true})
	require.EqualError(t, err, "failed detector")
}
