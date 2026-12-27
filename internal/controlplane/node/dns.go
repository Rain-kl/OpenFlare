// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// Address expiry and listener capabilities used for DNS publication.
const (
	IPv4Expired    = "ipv4_expired"
	ListenerReport = "listener_families"
	ListenerIPv4   = "listener_ipv4"
	ListenerIPv6   = "listener_ipv6"
)

// Addresses holds one node address per IP family.
type Addresses struct{ IPv4, IPv6 string }

// ReportedAddresses returns the latest address reports keyed by node ID for nodes that report listener families.
func ReportedAddresses(ctx context.Context, nodes []OpenFlareNode) (map[string]Addresses, error) {
	var ids []string
	for i := range nodes {
		if nodes[i].HasCapability(ListenerReport) {
			ids = append(ids, nodes[i].NodeID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	profiles, err := store.ListAddresses(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Addresses, len(profiles))
	for id, p := range profiles {
		out[id] = Addresses{p.IPv4, p.IPv6}
	}
	return out, nil
}

func familyAddress(raw string, v6 bool) string {
	ip, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.Unmap().Is6() != v6 {
		return ""
	}
	return ip.Unmap().String()
}

// EffectiveAddresses preserves single-address agents and applies each explicit override independently.
func (a Addresses) EffectiveAddresses(n *OpenFlareNode, publication bool) Addresses {
	if !n.HasCapability(ListenerReport) {
		a = Addresses{familyAddress(n.IP, false), familyAddress(n.IP, true)}
	} else {
		a.IPv4 = familyAddress(a.IPv4, false)
		a.IPv6 = familyAddress(a.IPv6, true)
		if publication && !n.HasCapability(ListenerIPv4) {
			a.IPv4 = ""
		}
		if publication && !n.HasCapability(ListenerIPv6) {
			a.IPv6 = ""
		}
	}
	if n.IPv4Override != "" {
		a.IPv4 = familyAddress(n.IPv4Override, false)
	}
	if n.IPv6Override != "" {
		a.IPv6 = familyAddress(n.IPv6Override, true)
	}
	return a
}

// DNSCandidate contains the address, status and load limits eligible for DNS publication.
type DNSCandidate struct {
	Addresses
	IPv4Issue, IPv6Issue  string
	NodeID                string
	Name                  string
	IP                    string
	Status                string
	Quarantined           bool
	LastSeenAt            *time.Time
	ASN                   uint32
	GeoLatitude           *float64
	GeoLongitude          *float64
	CapacityBandwidthMbps int
	CapacityConnections   int
	CapacityWeight        int
	Connections           int64
	Tags                  []DNSRoutingTag
}

// DNSRoutingTag contains a tag's matching key and effective routing weight.
type DNSRoutingTag struct {
	Key             string
	Name            string
	EffectiveWeight float64
}

// ListDNSCandidates includes live, offline and quarantined Edge records so publication can describe each state.
func ListDNSCandidates(ctx context.Context) ([]DNSCandidate, error) {
	rows, err := store.ListDNSCandidateRows(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DNSCandidate, 0, len(rows))
	ids := make([]string, 0, len(rows))
	byNode := make(map[string]int, len(rows))
	for i, row := range rows {
		byNode[row.NodeID] = i
		out = append(out, DNSCandidate{
			NodeID: row.NodeID, Name: row.Name, IP: row.IP, Status: row.Status, LastSeenAt: row.LastSeenAt,
			Quarantined: row.IsQuarantined(), ASN: row.ASN,
			GeoLatitude: row.GeoLatitude, GeoLongitude: row.GeoLongitude,
			CapacityBandwidthMbps: row.CapacityBandwidthMbps, CapacityConnections: row.CapacityConnections,
			CapacityWeight: row.CapacityWeight, Connections: row.EdgeConnections,
		})
		ids = append(ids, row.NodeID)
	}
	addresses, err := ReportedAddresses(ctx, rows)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		reported := addresses[rows[i].NodeID]
		candidate := &out[i]
		candidate.Addresses = reported.EffectiveAddresses(&rows[i], true)
		if candidate.IPv4 == "" {
			if rows[i].HasCapability(IPv4Expired) {
				candidate.IPv4Issue = "ipv4_probe_expired"
			} else if reported.IPv4 != "" {
				candidate.IPv4Issue = "ipv4_not_listening"
			}
		}
		if candidate.IPv6 == "" && reported.IPv6 != "" {
			candidate.IPv6Issue = "ipv6_not_listening"
		}
	}
	tags, err := store.ListRoutingTags(ctx, ids)
	if err != nil {
		logger.WarnF(ctx, "[Node] load DNS routing tags: %v", err)
		return out, nil
	}
	for _, tag := range tags {
		i := byNode[tag.NodeID]
		key := tag.Slug
		if tag.OwnerUserID != 0 {
			if tag.OwnerUserID != rows[i].OwnerUserID {
				continue
			}
			key = "tag:" + strconv.FormatUint(uint64(tag.TagID), 10)
		}
		weight := tag.DefaultWeight
		if tag.WeightOverride != nil && *tag.WeightOverride > 0 {
			weight = *tag.WeightOverride
		}
		if weight <= 0 {
			weight = 1
		}
		out[i].Tags = append(out[i].Tags, DNSRoutingTag{Key: key, Name: tag.Name, EffectiveWeight: weight})
	}
	return out, nil
}
