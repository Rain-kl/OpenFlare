// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package smartdns

import (
	"context"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"net"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedGoDNSServerAQuadANSAndECSScope(t *testing.T) {
	cleanup := setupSmartDNSTestDB(t)
	defer cleanup()
	ctx := context.Background()

	now := time.Now().UTC()
	require.NoError(t, repository.CreateOpenFlareNode(ctx, &model.OpenFlareNode{
		NodeID: "edge-fast", Name: "HK Fast", IP: "203.0.113.10", Status: "online", NodeType: "edge_node", LastSeenAt: &now, CapacityWeight: 100,
	}))
	require.NoError(t, repository.CreateOpenFlareNode(ctx, &model.OpenFlareNode{
		NodeID: "edge-v6", Name: "HK IPv6", IP: "2001:db8::10", Status: "online", NodeType: "edge_node", LastSeenAt: &now, CapacityWeight: 100,
	}))

	del := "edge.example.com"
	_, err := SaveSettings(ctx, SettingsInput{
		DelegationDomain: &del,
		NSHosts:          []string{"ns1.edge.example.com"},
	})
	require.NoError(t, err)

	policy, err := cpdns.CreatePolicy(ctx, cpdns.PolicyInput{
		Name:         "Default Policy",
		StrategyType: model.DNSPolicyStrategySmart,
		ScopeType:    model.DNSPolicyScopeAll,
		TTL:          60,
		MaxAnswers:   1,
		IsDefault:    new(true),
		Config:       cpdns.DefaultPolicyConfig(model.DNSPolicyStrategySmart),
	})
	require.NoError(t, err)

	_, err = DefaultSnapshotManager().Build(ctx)
	require.NoError(t, err)

	srv := NewEmbeddedGoDNSServer("127.0.0.1:0", defaultSnapshotManager)
	require.NoError(t, srv.Start(ctx))
	defer func() { _ = srv.Stop(context.Background()) }()

	client := &dns.Client{Net: "udp", Timeout: 3 * time.Second}

	// 1. Query A with IPv4 ECS (/24 scope expected in reply).
	msgA := new(dns.Msg)
	msgA.SetQuestion("cdn.edge.example.com.", dns.TypeA)
	msgA.SetEdns0(4096, false)
	opt := msgA.IsEdns0()
	opt.Option = append(opt.Option, &dns.EDNS0_SUBNET{
		Code:          dns.EDNS0SUBNET,
		Family:        1,
		SourceNetmask: 24,
		Address:       net.ParseIP("113.108.10.5"),
	})

	respA, _, err := client.Exchange(msgA, srv.Addr())
	require.NoError(t, err)
	assert.Equal(t, dns.RcodeSuccess, respA.Rcode)
	assert.True(t, respA.Authoritative)
	require.Len(t, respA.Answer, 1)
	aRec, ok := respA.Answer[0].(*dns.A)
	require.True(t, ok)
	assert.Equal(t, "203.0.113.10", aRec.A.String())

	var replyScope uint8
	if respOPT := respA.IsEdns0(); respOPT != nil {
		for _, o := range respOPT.Option {
			if ecs, ok := o.(*dns.EDNS0_SUBNET); ok {
				replyScope = ecs.SourceScope
			}
		}
	}
	assert.Equal(t, uint8(24), replyScope)

	// 2. Query AAAA with IPv6 ECS (/48 scope expected).
	msgAAAA := new(dns.Msg)
	msgAAAA.SetQuestion("cdn.edge.example.com.", dns.TypeAAAA)
	msgAAAA.SetEdns0(4096, false)
	msgAAAA.IsEdns0().Option = append(msgAAAA.IsEdns0().Option, &dns.EDNS0_SUBNET{
		Code:          dns.EDNS0SUBNET,
		Family:        2,
		SourceNetmask: 56,
		Address:       net.ParseIP("2408:8207::1"),
	})
	respAAAA, _, err := client.Exchange(msgAAAA, srv.Addr())
	require.NoError(t, err)
	require.Len(t, respAAAA.Answer, 1)
	aaaaRec, ok := respAAAA.Answer[0].(*dns.AAAA)
	require.True(t, ok)
	assert.Equal(t, "2001:db8::10", aaaaRec.AAAA.String())

	var v6Scope uint8
	if respOPT := respAAAA.IsEdns0(); respOPT != nil {
		for _, o := range respOPT.Option {
			if ecs, ok := o.(*dns.EDNS0_SUBNET); ok {
				v6Scope = ecs.SourceScope
			}
		}
	}
	assert.Equal(t, uint8(48), v6Scope)

	// 3. Query NS & SOA on delegation apex.
	msgNS := new(dns.Msg)
	msgNS.SetQuestion("edge.example.com.", dns.TypeNS)
	respNS, _, err := client.Exchange(msgNS, srv.Addr())
	require.NoError(t, err)
	require.Len(t, respNS.Answer, 1)

	// 4. Out-of-zone query returns REFUSED.
	msgRefused := new(dns.Msg)
	msgRefused.SetQuestion("unrelated.invalid.", dns.TypeA)
	respRefused, _, err := client.Exchange(msgRefused, srv.Addr())
	require.NoError(t, err)
	assert.Equal(t, dns.RcodeRefused, respRefused.Rcode)

	// 5. Repeat query hits L1 cache and preserves metrics counters.
	respA2, _, err := client.Exchange(msgA, srv.Addr())
	require.NoError(t, err)
	require.Len(t, respA2.Answer, 1)
	assert.GreaterOrEqual(t, srv.metrics.cacheHits.Load(), uint64(1))

	graph := &cpdns.FlowGraph{
		Nodes: []cpdns.FlowNode{
			{ID: "in", Type: "input"},
			{ID: "match", Type: "condition", Data: cpdns.FlowNodeData{Cases: []cpdns.FlowSwitchCase{
				{ID: "exact", Match: []cpdns.FlowPredicate{{Field: "ip", Values: []string{"113.108.10.5"}}}},
				{ID: "default"},
			}}},
			{ID: "pinned", Type: "action", Data: cpdns.FlowNodeData{
				StrictPool: true, Filters: &cpdns.PolicyFilters{NodeIDs: []string{"edge-fast"}}, TTL: new(30),
			}},
			{ID: "empty", Type: "action", Data: cpdns.FlowNodeData{NoData: true}},
			{ID: "out", Type: "output"},
		},
		Edges: []cpdns.FlowEdge{
			{Source: "in", Target: "match"},
			{Source: "match", SourceHandle: "exact", Target: "pinned"},
			{Source: "match", SourceHandle: "default", Target: "empty"},
			{Source: "pinned", Target: "out"},
			{Source: "empty", Target: "out"},
		},
	}
	_, err = cpdns.UpdatePolicy(ctx, policy.ID, cpdns.PolicyInput{
		Name: policy.Name, StrategyType: model.DNSPolicyStrategyCustom, Config: cpdns.PolicyConfig{Graph: graph},
	})
	require.NoError(t, err)
	_, err = DefaultSnapshotManager().Build(ctx)
	require.NoError(t, err)

	hits := srv.metrics.cacheHits.Load()
	coarse, _, err := client.Exchange(msgA, srv.Addr())
	require.NoError(t, err)
	require.Equal(t, dns.RcodeSuccess, coarse.Rcode)
	require.Empty(t, coarse.Answer)
	require.Len(t, coarse.Ns, 1)
	require.Zero(t, coarse.Ns[0].Header().Ttl)
	require.Equal(t, uint8(32), coarse.IsEdns0().Option[0].(*dns.EDNS0_SUBNET).SourceScope)
	msgA.IsEdns0().Option[0].(*dns.EDNS0_SUBNET).SourceNetmask = 32
	exact, _, err := client.Exchange(msgA, srv.Addr())
	require.NoError(t, err)
	require.Len(t, exact.Answer, 1)
	require.Equal(t, uint32(30), exact.Answer[0].Header().Ttl)
	require.Equal(t, "203.0.113.10", exact.Answer[0].(*dns.A).A.String())
	require.Equal(t, hits, srv.metrics.cacheHits.Load())
}
