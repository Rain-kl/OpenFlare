// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package nettools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

func resolveUpstreamEdges(ctx context.Context, asn uint32, sampledPrefix string) (map[edgePair]int, int, string) {
	edges := make(map[edgePair]int)
	if caidaPaths := netintel.LookupASUpstreamPaths(asn, 0, maxDirectUpstreams); len(caidaPaths) > 0 {
		for _, p := range caidaPaths {
			tallyUpstreamPathEdges(p, edges)
		}
		if len(edges) > 0 {
			return edges, len(caidaPaths), upstreamSourceCAIDA
		}
	}

	if sampledPrefix != "" {
		lgPaths, parsedCount, lgErr := fetchRIPEStatLookingGlassPaths(ctx, asn, sampledPrefix)
		if lgErr != nil {
			logger.WarnF(ctx, "[NetTools] RIPEstat looking-glass lookup for AS%d (%s) failed: %v", asn, sampledPrefix, lgErr)
		} else if len(lgPaths) > 0 {
			for _, p := range lgPaths {
				tallyUpstreamPathEdges(p, edges)
			}
			if len(edges) > 0 {
				return edges, parsedCount, upstreamSourceRIPEStatLG
			}
		}
	}

	neighPaths, neighErr := fetchRIPEStatNeighbourUpstreams(ctx, asn)
	if neighErr != nil {
		logger.WarnF(ctx, "[NetTools] RIPEstat asn-neighbours lookup for AS%d failed: %v", asn, neighErr)
	} else if len(neighPaths) > 0 {
		for _, e := range neighPaths {
			edges[edgePair{from: asn, to: e.ASN}] += max(1, e.Power)
		}
		if len(edges) > 0 {
			return edges, len(neighPaths), upstreamSourceRIPENeigh
		}
	}

	if settings.IsNetworkQualityEnabled(ctx) && db.Available(ctx) {
		if obsEdges := collectObservedDirectUpstreams(ctx, asn); len(obsEdges) > 0 {
			for peer, hits := range obsEdges {
				edges[edgePair{from: asn, to: peer}] += hits
			}
			return edges, len(edges), upstreamSourceObserved
		}
	}
	return edges, 0, upstreamSourceNone
}

func attributionForUpstreamSource(source string) string {
	switch source {
	case upstreamSourceRIPEStatLG, upstreamSourceRIPENeigh:
		return attributionRIPEStat
	case upstreamSourceCAIDA:
		return attributionCAIDA
	default:
		return attributionBGPToolsAnd
	}
}

func isPublicRouteASN(asn uint32) bool {
	if asn == 0 || asn == asnTransition32 {
		return false
	}
	if asn >= asnPrivate16Start && asn <= asnPrivate16End {
		return false
	}
	if asn >= asnPrivate32Start {
		return false
	}
	return true
}

func parseAndNormalizeLGASPath(raw string, originASN uint32) ([]uint32, bool) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) < minASPathTokens {
		return nil, false
	}
	dedup := make([]uint32, 0, len(fields))
	var prev uint32
	for _, tok := range fields {
		if strings.ContainsAny(tok, "{}[],") {
			break
		}
		val, err := strconv.ParseUint(tok, decimalBase, bitSize32)
		if err != nil || val == 0 || val > maxValidASN {
			return nil, false
		}
		asn := uint32(val)
		if !isPublicRouteASN(asn) {
			continue
		}
		if asn == prev {
			continue
		}
		dedup = append(dedup, asn)
		prev = asn
	}
	if len(dedup) < minASPathTokens || dedup[len(dedup)-1] != originASN {
		return nil, false
	}
	reversed := make([]uint32, len(dedup))
	for i := range dedup {
		reversed[i] = dedup[len(dedup)-1-i]
	}
	return truncateUpstreamSkeleton(reversed), true
}

func truncateUpstreamSkeleton(originFirst []uint32) []uint32 {
	if len(originFirst) < minASPathTokens {
		return originFirst
	}
	origin := originFirst[0]
	out := []uint32{origin}
	if pkgnetintel.IsTier1ASN(origin) {
		if pkgnetintel.IsTier1ASN(originFirst[1]) && originFirst[1] != origin {
			out = append(out, originFirst[1])
		}
		return out
	}

	nonTier1Count := 0
	for i := 1; i < len(originFirst); i++ {
		hop := originFirst[i]
		if hop == origin {
			continue
		}
		if pkgnetintel.IsTier1ASN(hop) {
			out = append(out, hop)
			if i+1 < len(originFirst) {
				next := originFirst[i+1]
				if next != hop && next != origin && pkgnetintel.IsTier1ASN(next) {
					out = append(out, next)
				}
			}
			break
		}
		if nonTier1Count >= maxTransitHopsPerPath {
			break
		}
		out = append(out, hop)
		nonTier1Count++
	}
	return out
}

func tallyUpstreamPathEdges(path []uint32, edges map[edgePair]int) {
	if len(path) < minASPathTokens {
		return
	}
	for i := 0; i < len(path)-1; i++ {
		from, to := path[i], path[i+1]
		if from == 0 || to == 0 || from == to {
			continue
		}
		edges[edgePair{from: from, to: to}]++
	}
}

type ripeLGEnvelope struct {
	Data struct {
		RRCs []struct {
			Peers []struct {
				ASPath string `json:"as_path"`
			} `json:"peers"`
		} `json:"rrcs"`
	} `json:"data"`
}

func fetchRIPEStatLookingGlassPaths(ctx context.Context, originASN uint32, prefix string) ([][]uint32, int, error) {
	endpoint, err := buildRIPEStatURL("/data/looking-glass/data.json", prefix)
	if err != nil {
		return nil, 0, err
	}
	body, err := fetchRIPEStatJSON(ctx, endpoint)
	if err != nil {
		return nil, 0, err
	}
	var env ripeLGEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, 0, fmt.Errorf("decode ripestat looking-glass response: %w", err)
	}

	var paths [][]uint32
	for _, rrc := range env.Data.RRCs {
		for _, peer := range rrc.Peers {
			if normalized, ok := parseAndNormalizeLGASPath(peer.ASPath, originASN); ok && len(normalized) >= minASPathTokens {
				paths = append(paths, normalized)
			}
		}
	}
	return paths, len(paths), nil
}

type ripeNeighbourItem struct {
	ASN   uint32
	Power int
}

type ripeNeighboursEnvelope struct {
	Data struct {
		Neighbours []struct {
			ASN   uint32 `json:"asn"`
			Type  string `json:"type"`
			Power int    `json:"power"`
		} `json:"neighbours"`
	} `json:"data"`
}

func fetchRIPEStatNeighbourUpstreams(ctx context.Context, originASN uint32) ([]ripeNeighbourItem, error) {
	endpoint, err := buildRIPEStatURL("/data/asn-neighbours/data.json", fmt.Sprintf("AS%d", originASN))
	if err != nil {
		return nil, err
	}
	body, err := fetchRIPEStatJSON(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	var env ripeNeighboursEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode ripestat asn-neighbours response: %w", err)
	}

	items := make([]ripeNeighbourItem, 0)
	for _, nb := range env.Data.Neighbours {
		if nb.Type != ripeRelationLeft || !isPublicRouteASN(nb.ASN) || nb.ASN == originASN {
			continue
		}
		items = append(items, ripeNeighbourItem{ASN: nb.ASN, Power: nb.Power})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Power != items[j].Power {
			return items[i].Power > items[j].Power
		}
		return items[i].ASN < items[j].ASN
	})
	if len(items) > maxNeighboursFallback {
		items = items[:maxNeighboursFallback]
	}
	return items, nil
}

func buildRIPEStatURL(path, resource string) (string, error) {
	u, err := url.Parse(currentRIPEStatBaseURL() + path)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("resource", resource)
	q.Set("sourceapp", "openflare")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func fetchRIPEStatJSON(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "OpenFlare-NetTools/1.0 (+https://github.com/Rain-kl/OpenFlare)")
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: ripeStatHTTPTimeout}
	resp, err := client.Do(req) //nolint:gosec // endpoint builds from static path and sanitized ASN/CIDR query
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ripestat returned status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxRIPEStatResponseBytes))
}

func collectObservedDirectUpstreams(ctx context.Context, originASN uint32) map[uint32]int {
	edges, err := networkquality.ListOpenFlareASTopologyEdgesByASN(ctx, originASN)
	if err != nil || len(edges) == 0 {
		return nil
	}
	out := make(map[uint32]int)
	for _, edge := range edges {
		if edge == nil || edge.SrcASN == 0 || edge.DstASN == 0 || edge.SrcASN == edge.DstASN {
			continue
		}
		var peer uint32
		switch {
		case edge.DstASN == originASN:
			peer = edge.SrcASN
		case edge.SrcASN == originASN:
			peer = edge.DstASN
		default:
			continue
		}
		if pkgnetintel.IsTier1ASN(peer) || edge.SampleCount > 0 {
			out[peer] += max(1, edge.SampleCount)
		}
	}
	return out
}

func loadObservedEdgeLookup(ctx context.Context) map[edgePair]observedEdgeStats {
	lookup := make(map[edgePair]observedEdgeStats)
	if !settings.IsNetworkQualityEnabled(ctx) || !db.Available(ctx) {
		return lookup
	}
	rows, err := networkquality.ListOpenFlareASTopologyEdges(ctx, upstreamObservedEdgeLimit)
	if err != nil {
		return lookup
	}
	for _, row := range rows {
		if row == nil || row.SrcASN == 0 || row.DstASN == 0 || row.SrcASN == row.DstASN {
			continue
		}
		stats := observedEdgeStats{
			avgRTTMs:    row.AvgHopRTTMs,
			sampleCount: int64(row.SampleCount),
		}
		lookup[edgePair{from: row.SrcASN, to: row.DstASN}] = stats
		lookup[edgePair{from: row.DstASN, to: row.SrcASN}] = stats
	}
	return lookup
}

func getRIPEStatNeighborsCached(ctx context.Context, originASN uint32, limit int) []ASNeighborItem {
	if originASN == 0 {
		return nil
	}
	cacheKey := fmt.Sprintf("%s%d", neighborsRedisKeyPrefix, originASN)
	now := time.Now().UTC()

	if entry, ok := ripeNeighborsRAM.GetIfPresent(cacheKey); ok {
		if now.Before(entry.ExpiresAt) {
			return sliceNeighborItems(entry.Items, limit)
		}
		ripeNeighborsRAM.Invalidate(cacheKey)
	}
	if db.Redis != nil {
		var cached []ASNeighborItem
		if err := db.GetJSON(ctx, cacheKey, &cached); err == nil {
			ttl := upstreamCacheTTL
			if len(cached) == 0 {
				ttl = upstreamEmptyCacheTTL
			}
			ripeNeighborsRAM.Set(cacheKey, cachedNeighborsEntry{
				Items:     cloneNeighborItems(cached),
				ExpiresAt: now.Add(ttl),
			})
			return sliceNeighborItems(cached, limit)
		}
	}

	fetched, err := fetchRIPEStatAllNeighbors(ctx, originASN)
	if err != nil {
		logger.WarnF(ctx, "[NetTools] RIPEstat full neighbors fallback for AS%d failed: %v", originASN, err)
		return nil
	}
	ttl := upstreamCacheTTL
	if len(fetched) == 0 {
		ttl = upstreamEmptyCacheTTL
	}
	ripeNeighborsRAM.Set(cacheKey, cachedNeighborsEntry{
		Items:     cloneNeighborItems(fetched),
		ExpiresAt: now.Add(ttl),
	})
	if db.Redis != nil {
		if saveErr := db.SetJSON(ctx, cacheKey, fetched, ttl); saveErr != nil {
			logger.WarnF(ctx, "[NetTools] persist RIPEstat neighbors cache %s failed: %v", cacheKey, saveErr)
		}
	}
	return sliceNeighborItems(fetched, limit)
}

type aggregatedNeighbor struct {
	asn      uint32
	hasLeft  bool
	hasRight bool
	power    int
}

func fetchRIPEStatAllNeighbors(ctx context.Context, originASN uint32) ([]ASNeighborItem, error) {
	endpoint, err := buildRIPEStatURL("/data/asn-neighbours/data.json", fmt.Sprintf("AS%d", originASN))
	if err != nil {
		return nil, err
	}
	body, err := fetchRIPEStatJSON(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	var env ripeNeighboursEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode ripestat asn-neighbours response: %w", err)
	}

	byASN := make(map[uint32]*aggregatedNeighbor)
	for _, nb := range env.Data.Neighbours {
		if !isPublicRouteASN(nb.ASN) || nb.ASN == originASN {
			continue
		}
		agg := byASN[nb.ASN]
		if agg == nil {
			agg = &aggregatedNeighbor{asn: nb.ASN}
			byASN[nb.ASN] = agg
		}
		agg.power += max(0, nb.Power)
		switch nb.Type {
		case ripeRelationLeft:
			agg.hasLeft = true
		case ripeRelationRight:
			agg.hasRight = true
		}
	}

	sorted := make([]*aggregatedNeighbor, 0, len(byASN))
	for _, agg := range byASN {
		sorted = append(sorted, agg)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].power != sorted[j].power {
			return sorted[i].power > sorted[j].power
		}
		return sorted[i].asn < sorted[j].asn
	})
	if len(sorted) > maxCachedNeighbors {
		sorted = sorted[:maxCachedNeighbors]
	}

	out := make([]ASNeighborItem, 0, len(sorted))
	for _, agg := range sorted {
		out = append(out, buildRIPEStatNeighborItem(agg))
	}
	return out, nil
}

func buildRIPEStatNeighborItem(agg *aggregatedNeighbor) ASNeighborItem {
	relation := pkgnetintel.RelationPeer
	switch {
	case agg.hasLeft && agg.hasRight:
		relation = pkgnetintel.RelationPeer
	case agg.hasLeft:
		relation = pkgnetintel.RelationProvider
	case agg.hasRight:
		relation = pkgnetintel.RelationCustomer
	}
	item := ASNeighborItem{
		PeerASN:  agg.asn,
		Relation: relation,
	}
	if info := netintel.LookupASN(agg.asn); info != nil {
		item.PeerName = info.Name
		item.PeerCountry = info.Country
		item.PeerClass = info.Class
		if len(info.Tags) > 0 {
			item.Tags = append([]string(nil), info.Tags...)
		}
	}
	if strings.TrimSpace(item.PeerName) == "" {
		item.PeerName = pkgnetintel.ShortASNLabel(agg.asn, "")
	}
	return item
}
