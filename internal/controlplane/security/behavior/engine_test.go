// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"context"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/crowdsecurity/crowdsec/pkg/pipeline"
	"github.com/stretchr/testify/require"
)

func signal(i int, at time.Time) logstore.RequestSignal {
	return logstore.RequestSignal{NodeID: "edge", Host: "example.org", SiteRouteID: 71, IP: netip.MustParseAddr("192.0.2.1"), RequestID: fmt.Sprintf("%032x", i), StartedAtUnixUs: at.UnixMicro(), AttackRule: true}
}

func TestEventTimeWindow(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Microsecond)
	now := start.Add(time.Second)
	w := pendingWindow{seen: make(map[string]logstore.RequestSignal)}
	var got []logstore.RequestSignal
	record := func(s logstore.RequestSignal) { got = append(got, s) }
	first := signal(1, start)
	forwarded := first
	forwarded.NodeID = "other-edge"
	for _, s := range []logstore.RequestSignal{signal(3, start.Add(time.Microsecond)), signal(2, start), first, forwarded, signal(4, start.Add(-time.Hour)), signal(5, now.Add(time.Minute))} {
		w.admit(s, now)
	}
	w.seal(start.Add(reorderDelay), record)
	require.Equal(t, []logstore.RequestSignal{first, signal(2, start)}, got)
	w.seal(start.Add(reorderDelay+time.Microsecond), record)
	w.admit(first, now.Add(reorderDelay-time.Second))
	w.admit(signal(10, start), now)
	w.seal(now.Add(time.Hour), record)
	require.Len(t, got, 3)
	require.EqualValues(t, 3, w.missed)
	require.Empty(t, w.items)
}

func TestConflictIsExcludedBeforeSealing(t *testing.T) {
	w := pendingWindow{seen: make(map[string]logstore.RequestSignal)}
	now := time.Now().UTC()
	s := signal(1, now)
	w.admit(s, now)
	s.SiteRouteID++
	w.admit(s, now)
	w.seal(now.Add(reorderDelay), func(logstore.RequestSignal) { t.Fatal("conflict emitted") })
	require.EqualValues(t, 1, w.missed)
}

func TestCrowdSecEventTimeAndEvidence(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
	var out []Evidence
	e, err := loadEngine(func(x Evidence) { out = append(out, x) })
	require.NoError(t, err)
	defer e.close()
	ctx := t.Context()
	for i := 1; i <= 4; i++ {
		s := signal(i, start.Add(time.Duration(i-1)*time.Second))
		require.True(t, e.add(ctx, s))
		s.Host = "alias.example.org"
		require.True(t, e.add(ctx, s))
		s.SiteRouteID = 72
		require.True(t, e.add(ctx, s))
	}
	select {
	case <-e.results:
		t.Fatal("cross-scope overflow")
	default:
	}
	require.True(t, e.add(ctx, signal(5, start.Add(4*time.Second))))
	var result pipeline.Event
	select {
	case result = <-e.results:
	case <-time.After(3 * time.Second):
		t.Fatal("missing real overflow")
	}
	scope := e.active[result.Overflow.Mapkey]
	e.finish(result)
	require.Len(t, out, 1)
	hit := out[0]
	require.Equal(t, AttackRuleBurst, hit.Scenario)
	require.Equal(t, scenarioVersion, hit.Version)
	require.Equal(t, start, hit.StartedAt)
	require.Equal(t, start.Add(4*time.Second), hit.EndedAt)
	require.EqualValues(t, 71, hit.SiteRouteID)
	require.Equal(t, "example.org", hit.Host)
	require.EqualValues(t, 5, hit.Count)
	require.Len(t, hit.RequestIDs, 5)
	require.Equal(t, signal(5, start).RequestID, hit.RequestIDs[4])
	got, ok := normalize(result, scope)
	require.True(t, ok)
	require.Equal(t, hit, got)
	result.Overflow.Whitelisted = true
	_, ok = normalize(result, scope)
	require.False(t, ok)
	result.Overflow.Whitelisted = false
	*result.Overflow.Alert.Simulated = true
	_, ok = normalize(result, scope)
	require.False(t, ok)
	_, ok = normalize(pipeline.Event{Type: pipeline.OVFLW}, scope)
	require.False(t, ok)
	e.close()
	require.Len(t, out, 1)
	require.Zero(t, e.store.Len())
}

func TestRateSeriesDoesNotCompressSlowReplay(t *testing.T) {
	var out []Evidence
	e, err := loadEngine(func(x Evidence) { out = append(out, x) })
	require.NoError(t, err)
	defer e.close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := time.Now().UTC().Truncate(time.Microsecond)
	for i := 1; i <= 15; i++ {
		s := signal(i, start.Add(time.Duration(i)*time.Minute))
		s.AttackRule, s.StatusCode = false, 429
		require.True(t, e.add(ctx, s))
	}
	e.close()
	require.Empty(t, out)
	for i := 1; i <= 11; i++ {
		s := signal(i, start.Add(time.Duration(i)*time.Microsecond))
		s.AttackRule, s.StatusCode = false, 429
		require.True(t, e.add(ctx, s))
	}
	select {
	case result := <-e.results:
		e.finish(result)
	case <-time.After(3 * time.Second):
		t.Fatal("missing rate series")
	}
	require.Len(t, out, 1)
	require.Equal(t, RateLimitBurst, out[0].Scenario)
	cancel()
	e.close()
	require.Len(t, out, 1)
}

func TestCancellationDrainsActiveBuckets(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e, err := loadEngine(func(Evidence) { t.Error("cancellation reported as detection") })
	require.NoError(t, err)
	for i := range 32 {
		s := signal(i+1, time.Now())
		s.SiteRouteID += uint64(i)
		require.True(t, e.add(ctx, s))
	}
	cancel()
	e.close()
	require.Empty(t, e.active)
}
