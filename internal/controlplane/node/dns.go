// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"strconv"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// DNSCandidate contains the address, status and load limits eligible for DNS publication.
type DNSCandidate struct {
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
			CapacityWeight: row.CapacityWeight, Connections: row.OpenrestyConnections,
		})
		ids = append(ids, row.NodeID)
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
