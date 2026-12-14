// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"net/netip"
	"strings"
	"testing"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/stretchr/testify/require"
)

func TestProjectedRequestRequiresTrustedScopeAndPrimaryDecision(t *testing.T) {
	rule := uint32(100)
	now := time.Now().UTC()
	r := m.NodeAccessLog{
		NodeID: "edge-1", StartedAtUnixUs: now.UnixMicro(), LoggedAt: now, RequestID: strings.Repeat("b", 32),
		Host: "Test.Example.", SiteRouteID: 8, SiteReleaseSequence: 1, SitePayloadChecksum: strings.Repeat("a", 64),
		ClientIPSource: "trusted_proxy", RemoteAddr: "::ffff:192.0.2.4", StatusCode: 403,
		WAFAction: "blocked", DetectionCount: 1, SecurityEvents: []m.RequestSecurityEvent{
			{Reason: "attack_protection", RuleID: &rule, RuleLevel: "hard_block"},
		},
	}
	s, ok := ProjectRequest(&r)
	require.True(t, ok)
	require.Equal(t, RequestSignal{NodeID: r.NodeID, Host: "test.example", SiteRouteID: 8, IP: netip.MustParseAddr("192.0.2.4"), RequestID: r.RequestID, StartedAtUnixUs: r.StartedAtUnixUs, StatusCode: 403, AttackRule: true}, s)

	unrouted := r
	unrouted.SiteRouteID, unrouted.SiteReleaseSequence, unrouted.SitePayloadChecksum = 0, 0, ""
	unrouted.WAFAction, unrouted.DetectionCount, unrouted.SecurityEvents = "", 0, nil
	unrouted.StatusCode, unrouted.Path = 421, "/citrix/storeweb/probe"
	us, ok := ProjectRequest(&unrouted)
	require.True(t, ok)
	require.Zero(t, us.SiteRouteID)
	require.False(t, us.AttackRule)
	require.Equal(t, "/citrix/storeweb/probe", us.Path)

	for _, mutate := range []func(*m.NodeAccessLog){
		func(x *m.NodeAccessLog) { x.NodeID = "" },
		func(x *m.NodeAccessLog) { x.SiteRouteID = 0 },
		func(x *m.NodeAccessLog) { x.SitePayloadChecksum = "" },
		func(x *m.NodeAccessLog) { x.ClientIPSource = "" },
		func(x *m.NodeAccessLog) { x.RequestID = strings.Repeat("0", 32) },
		func(x *m.NodeAccessLog) { x.StartedAtUnixUs = 0 },
		func(x *m.NodeAccessLog) { x.StartedAtUnixUs++ },
		func(x *m.NodeAccessLog) { x.RemoteAddr = "::ffff:10.0.0.1" },
		func(x *m.NodeAccessLog) { x.RemoteAddr = "invalid" },
	} {
		x := r
		mutate(&x)
		_, ok := ProjectRequest(&x)
		require.False(t, ok)
	}
	for _, tc := range []struct {
		level  string
		proof  *bool
		status int32
		want   bool
	}{
		{"essential", new(true), 400, true},
		{"balanced", new(true), 403, true},
		{"strict", new(true), 599, true},
		{"balanced", nil, 403, false},
		{"balanced", new(false), 403, false},
		{"balanced", new(true), 0, false},
		{"balanced", new(true), 200, false},
		{"balanced", new(true), 600, false},
		{"observe", new(true), 403, false},
		{"enabled", nil, 403, true},
	} {
		x := r
		x.StatusCode = tc.status
		e := x.SecurityEvents[0]
		e.RuleLevel, e.EffectiveAttackRule = tc.level, tc.proof
		x.SecurityEvents = []m.RequestSecurityEvent{e}
		live, ok := ProjectRequest(&x)
		require.True(t, ok)
		require.Equal(t, tc.want, live.AttackRule)
	}
	for _, mutate := range []func(*m.NodeAccessLog){
		func(x *m.NodeAccessLog) { x.WAFAction = "observed" },
		func(x *m.NodeAccessLog) { x.DetectionsTruncated = 1 },
		func(x *m.NodeAccessLog) { x.SecurityEvents = nil },
		func(x *m.NodeAccessLog) {
			x.SecurityEvents = append([]m.RequestSecurityEvent{{Reason: "ip_match"}}, x.SecurityEvents...)
			x.DetectionCount++
		},
	} {
		x := r
		mutate(&x)
		s, ok := ProjectRequest(&x)
		require.True(t, ok)
		require.False(t, s.AttackRule)
	}
}

func TestPathProjection(t *testing.T) {
	for _, tc := range []struct {
		status int32
		raw    string
		want   string
	}{
		{404, "/Catalog/A?item=25", "/Catalog/A"},
		{403, "/docs/ABC#intro", "/docs/ABC"},
		{404, "/" + strings.Repeat("A", 99), "/" + strings.Repeat("A", 99)},
		{404, "/" + strings.Repeat("A", 255), "/" + strings.Repeat("A", 255)},
		{404, "/" + strings.Repeat("A", 300), "/" + strings.Repeat("A", 255)},
		{404, "/" + strings.Repeat("啊", 85), "/" + strings.Repeat("啊", 85)},
		{404, "/" + strings.Repeat("啊", 90), "/" + strings.Repeat("啊", 85)},
		{200, "/Catalog/A", ""},
		{404, "catalogue", ""},
		{404, "/broken\xff", ""},
	} {
		got := candidatePath(&m.NodeAccessLog{StatusCode: tc.status, Path: tc.raw})
		require.Equal(t, tc.want, got)
	}
}
