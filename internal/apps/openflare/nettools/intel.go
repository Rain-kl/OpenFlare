// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package nettools

import (
	"context"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

// LookupIP resolves geolocation, ASN, bgp.tools routing table metadata, and neighbor graph for an IP or hostname.
func LookupIP(ctx context.Context, rawQuery string) (*IPLookupResponse, error) {
	query := strings.TrimSpace(rawQuery)
	if query == "" {
		return nil, newValidationError(errLookupInputRequired)
	}

	ips, err := resolveLookupTargetIPs(ctx, query)
	if err != nil {
		return nil, err
	}

	results := make([]*pkgnetintel.IPLookupResult, 0, len(ips))
	for _, ip := range ips {
		if res := lookupIPWithFallback(ctx, ip); res != nil {
			results = append(results, res)
		}
	}
	var primary *pkgnetintel.IPLookupResult
	var asnInfo *pkgnetintel.ASNInfo
	var neighbors []ASNeighborItem
	attribution := attributionBGPTools
	if len(results) > 0 {
		primary = results[0]
		attribution = lookupAttributionForResult(primary)
		if primary.ASN > 0 {
			asnInfo = lookupASNWithFallback(ctx, primary.ASN)
			neighbors = buildCombinedNeighbors(ctx, primary.ASN, ipNeighborsLimit)
			if asnInfo != nil && asnInfo.NeighborCnt == 0 && len(neighbors) > 0 {
				asnInfo.NeighborCnt = len(neighbors)
			}
		}
	}
	if neighbors == nil {
		neighbors = []ASNeighborItem{}
	}

	return &IPLookupResponse{
		Query:       query,
		ResolvedIPs: ips,
		Primary:     primary,
		AllResults:  results,
		ASNInfo:     asnInfo,
		Neighbors:   neighbors,
		Attribution: attribution,
	}, nil
}

// LookupASN returns ASN metadata and merged CAIDA + observed topology neighbors.
func LookupASN(ctx context.Context, asn uint32) (*ASNDetailResponse, error) {
	if asn == 0 {
		return nil, newValidationError(errInvalidASN)
	}
	attribution := attributionBGPTools
	info := netintel.LookupASN(asn)
	if info == nil {
		info = lookupASNWithFallback(ctx, asn)
		if len(netintel.Statuses()) == 0 {
			attribution = attributionRIPEStatOnly
		}
	}
	neighbors := buildCombinedNeighbors(ctx, asn, asnNeighborsLimit)
	if info == nil {
		info = &pkgnetintel.ASNInfo{ASN: asn}
	}
	if info.NeighborCnt == 0 && len(neighbors) > 0 {
		info.NeighborCnt = len(neighbors)
	}
	return &ASNDetailResponse{
		ASNInfo:     info,
		Neighbors:   neighbors,
		Attribution: attribution,
	}, nil
}

// ListASNPrefixes returns paginated prefixes announced by asn.
func ListASNPrefixes(ctx context.Context, asn uint32, family string, page, pageSize int) (*ASNPrefixesResponse, error) {
	if asn == 0 {
		return nil, newValidationError(errInvalidASN)
	}
	attribution := attributionBGPTools
	records, total := netintel.ListASNPrefixes(asn, family, page, pageSize)
	if total == 0 {
		records, total = listASNPrefixesWithFallback(ctx, asn, family, page, pageSize)
		if len(netintel.Statuses()) == 0 {
			attribution = attributionRIPEStatOnly
		}
	}
	if records == nil {
		records = []pkgnetintel.PrefixRecord{}
	}
	return &ASNPrefixesResponse{
		ASN:         asn,
		Total:       int64(total),
		Results:     records,
		Attribution: attribution,
	}, nil
}

func buildCombinedNeighbors(ctx context.Context, asn uint32, limit int) []ASNeighborItem {
	seen := make(map[uint32]int)
	out := make([]ASNeighborItem, 0)

	for _, n := range netintel.LookupASNeighbors(asn, limit) {
		seen[n.PeerASN] = len(out)
		out = append(out, ASNeighborItem{
			PeerASN:     n.PeerASN,
			PeerName:    n.PeerName,
			PeerCountry: n.PeerCountry,
			PeerClass:   n.PeerClass,
			Relation:    n.Relation,
			Tags:        n.Tags,
		})
	}
	if len(out) == 0 {
		for _, n := range getRIPEStatNeighborsCached(ctx, asn, limit) {
			seen[n.PeerASN] = len(out)
			out = append(out, n)
		}
	}

	if !settings.IsNetworkQualityEnabled(ctx) {
		return out
	}

	observed, err := networkquality.ListOpenFlareASTopologyEdgesByASN(ctx, asn)
	if err != nil {
		logger.WarnF(ctx, "[NetTools] list observed AS topology edges for AS%d failed: %v", asn, err)
		return out
	}
	for _, edge := range observed {
		out = mergeObservedNeighbor(out, seen, asn, edge, limit)
	}
	return out
}

func mergeObservedNeighbor(
	out []ASNeighborItem,
	seen map[uint32]int,
	asn uint32,
	edge *model.OpenFlareASTopologyEdge,
	limit int,
) []ASNeighborItem {
	if edge == nil {
		return out
	}
	peerASN := edge.DstASN
	if peerASN == asn {
		peerASN = edge.SrcASN
	}
	if peerASN == 0 || peerASN == asn {
		return out
	}
	if idx, ok := seen[peerASN]; ok {
		out[idx].ObservedRTT = edge.AvgHopRTTMs
		out[idx].SampleCount = edge.SampleCount
		return out
	}
	if len(out) >= limit {
		return out
	}
	item := ASNeighborItem{
		PeerASN:     peerASN,
		Relation:    pkgnetintel.RelationObserved,
		ObservedRTT: edge.AvgHopRTTMs,
		SampleCount: edge.SampleCount,
	}
	if peerInfo := netintel.LookupASN(peerASN); peerInfo != nil {
		item.PeerName = peerInfo.Name
		item.PeerCountry = peerInfo.Country
		item.PeerClass = peerInfo.Class
		item.Tags = peerInfo.Tags
	}
	seen[peerASN] = len(out)
	return append(out, item)
}
