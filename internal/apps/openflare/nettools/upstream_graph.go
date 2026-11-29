// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package nettools

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/Rain-kl/Wavelet/internal/apps/openflare/netintel"
	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/platform/lifecycle"
	"github.com/Rain-kl/Wavelet/pkg/cache/ram"
	"github.com/Rain-kl/Wavelet/pkg/logger"
)

const (
	defaultRIPEStatBaseURL   = "https://stat.ripe.net"
	ripeStatHTTPTimeout      = 10 * time.Second
	maxRIPEStatResponseBytes = 8 * 1024 * 1024

	upstreamCacheMaxEntries   = 512
	upstreamCacheTTL          = 6 * time.Hour
	upstreamEmptyCacheTTL     = 5 * time.Minute
	upstreamRedisKeyPrefix    = "nettools:asn_upstream:"
	neighborsRedisKeyPrefix   = "nettools:asn_neighbors:"
	upstreamInvalidationChan  = "nettools:asn_upstream_invalidation"
	upstreamPrefixScanLimit   = 200
	upstreamObservedEdgeLimit = 200
	maxCachedNeighbors        = 100
	ripeRelationLeft          = "left"
	ripeRelationRight         = "right"

	maxDirectUpstreams    = 12
	maxTransitHopsPerPath = 2
	maxTransitNodes       = 12
	maxTier1Targets       = 16
	maxNeighboursFallback = 12
	minASPathTokens       = 2
	maxTransitLayer       = 2

	asnTransition32        = 23456
	asnPrivate16Start      = 64512
	asnPrivate16End        = 65535
	asnPrivate32Start      = 4200000000
	maxValidASN            = 4294967295
	decimalBase            = 10
	bitSize32              = 32
	attributionBGPToolsAnd = "Data powered by bgp.tools"
	attributionRIPEStat    = "Data powered by bgp.tools & RIPEstat (RIPE NCC)"
	attributionCAIDA       = "Data powered by bgp.tools & CAIDA"

	upstreamRoleOrigin        = "origin"
	upstreamRoleTransit       = "transit"
	upstreamRoleTier1Upstream = "tier1_upstream"
	upstreamRoleTier1         = "tier1"

	edgeKindUpstream          = "upstream"
	edgeKindTier1Interconnect = "tier1_interconnect"
	edgeKindObserved          = "observed"

	upstreamSourceCAIDA      = "caida"
	upstreamSourceRIPEStatLG = "ripestat_lg"
	upstreamSourceRIPENeigh  = "ripestat_neighbours"
	upstreamSourceObserved   = "observed"
	upstreamSourceNone       = "none"

	prefixFamilyIPv4 = "ipv4"
	prefixFamilyIPv6 = "ipv6"
)

// ASUpstreamNode represents one AS vertex in the layered upstream routing graph.
type ASUpstreamNode struct {
	ASN       uint32   `json:"asn"`
	Name      string   `json:"name"`
	ShortName string   `json:"short_name"`
	Country   string   `json:"country"`
	Class     string   `json:"class"`
	Tags      []string `json:"tags,omitempty"`
	Role      string   `json:"role"`
	Layer     int      `json:"layer"`
	IsTier1   bool     `json:"is_tier1"`
	PathHits  int      `json:"path_hits"`
}

// ASUpstreamEdge represents one directed upstream or Tier-1 interconnect link.
type ASUpstreamEdge struct {
	From          uint32  `json:"from"`
	To            uint32  `json:"to"`
	Kind          string  `json:"kind"`
	PathHits      int     `json:"path_hits"`
	ObservedRTTMs float64 `json:"observed_rtt_ms,omitempty"`
	SampleCount   int64   `json:"sample_count,omitempty"`
}

// ASNUpstreamGraphResponse is returned by GET /api/v1/d/network-tools/lookup/asn/{asn}/upstream-graph.
type ASNUpstreamGraphResponse struct {
	OriginASN        uint32           `json:"origin_asn"`
	SampledPrefix    string           `json:"sampled_prefix,omitempty"`
	DataSource       string           `json:"data_source"`
	Attribution      string           `json:"attribution"`
	TotalPathsParsed int              `json:"total_paths_parsed"`
	Nodes            []ASUpstreamNode `json:"nodes"`
	Edges            []ASUpstreamEdge `json:"edges"`
	Cached           bool             `json:"cached"`
	GeneratedAt      time.Time        `json:"generated_at"`
}

type cachedUpstreamEntry struct {
	Response  ASNUpstreamGraphResponse `json:"response"`
	ExpiresAt time.Time                `json:"expires_at"`
}

type cachedNeighborsEntry struct {
	Items     []ASNeighborItem `json:"items"`
	ExpiresAt time.Time        `json:"expires_at"`
}

var (
	upstreamGraphRAM = ram.MustNew[string, cachedUpstreamEntry](ram.Options{
		MaximumSize: upstreamCacheMaxEntries,
	})
	ripeNeighborsRAM = ram.MustNew[string, cachedNeighborsEntry](ram.Options{
		MaximumSize: upstreamCacheMaxEntries,
	})
	upstreamListenerMu     sync.Mutex
	upstreamListenerActive bool

	ripeStatMu      sync.RWMutex
	ripeStatBaseURL = defaultRIPEStatBaseURL
)

// SetRIPEStatBaseURLForTest overrides the RIPEstat API base URL for unit tests and returns a cleanup callback.
func SetRIPEStatBaseURLForTest(baseURL string) func() {
	ripeStatMu.Lock()
	prev := ripeStatBaseURL
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		ripeStatBaseURL = defaultRIPEStatBaseURL
	} else {
		ripeStatBaseURL = trimmed
	}
	ripeStatMu.Unlock()
	return func() {
		ripeStatMu.Lock()
		ripeStatBaseURL = prev
		ripeStatMu.Unlock()
	}
}

func currentRIPEStatBaseURL() string {
	ripeStatMu.RLock()
	v := ripeStatBaseURL
	ripeStatMu.RUnlock()
	return v
}

// ResetUpstreamGraphCacheForTest clears process-local RAM cache entries for tests.
func ResetUpstreamGraphCacheForTest() {
	upstreamGraphRAM.InvalidateAll()
	ripeNeighborsRAM.InvalidateAll()
}

func ensureUpstreamCacheInvalidationListener(ctx context.Context) {
	if db.Redis == nil {
		return
	}
	upstreamListenerMu.Lock()
	if upstreamListenerActive {
		upstreamListenerMu.Unlock()
		return
	}
	upstreamListenerActive = true
	upstreamListenerMu.Unlock()

	subCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	pubsub := db.Redis.Subscribe(subCtx, db.PrefixedKey(upstreamInvalidationChan))
	lifecycle.OnShutdown("nettools upstream graph cache invalidation", func(context.Context) error {
		cancel()
		return pubsub.Close()
	})
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.ErrorF(subCtx, "[NetTools] upstream cache invalidation listener panic recovered: %v", r)
			}
		}()
		for msg := range pubsub.Channel() {
			key := strings.TrimSpace(msg.Payload)
			if key == "" {
				continue
			}
			upstreamGraphRAM.Invalidate(key)
		}
	}()
}

// GetASNUpstreamGraph resolves a layered upstream connectivity DAG (Origins -> Upstreams -> Tier 1 ISPs)
// for target asn using local CAIDA, RIPEstat Looking Glass, RIPEstat ASN Neighbours, and observed edges.
func GetASNUpstreamGraph(
	ctx context.Context,
	asn uint32,
	preferredPrefix string,
	forceRefresh bool,
) (*ASNUpstreamGraphResponse, error) {
	if asn == 0 {
		return nil, errors.New(errInvalidASN)
	}
	ensureUpstreamCacheInvalidationListener(ctx)

	sampledPrefix := pickUpstreamSamplePrefix(asn, preferredPrefix)
	cacheKey := buildUpstreamCacheKey(asn, sampledPrefix)

	if !forceRefresh {
		if cached := loadCachedUpstreamGraph(ctx, cacheKey); cached != nil {
			return cached, nil
		}
	}

	edges, totalPaths, dataSource := resolveUpstreamEdges(ctx, asn, sampledPrefix)

	observedLookup := loadObservedEdgeLookup(ctx)
	nodes, finalEdges := buildLayeredUpstreamGraph(asn, dataSource, edges, observedLookup)
	resp := &ASNUpstreamGraphResponse{
		OriginASN:        asn,
		SampledPrefix:    sampledPrefix,
		DataSource:       dataSource,
		Attribution:      attributionForUpstreamSource(dataSource),
		TotalPathsParsed: totalPaths,
		Nodes:            nodes,
		Edges:            finalEdges,
		Cached:           false,
		GeneratedAt:      time.Now().UTC(),
	}

	saveCachedUpstreamGraph(ctx, cacheKey, resp, forceRefresh)
	return resp, nil
}

type edgePair struct {
	from uint32
	to   uint32
}

type observedEdgeStats struct {
	avgRTTMs    float64
	sampleCount int64
}

func buildUpstreamCacheKey(asn uint32, sampledPrefix string) string {
	norm := strings.TrimSpace(sampledPrefix)
	if norm == "" {
		norm = "auto"
	}
	return fmt.Sprintf("%s%d:%s", upstreamRedisKeyPrefix, asn, norm)
}

func loadCachedUpstreamGraph(ctx context.Context, cacheKey string) *ASNUpstreamGraphResponse {
	now := time.Now().UTC()
	if entry, ok := upstreamGraphRAM.GetIfPresent(cacheKey); ok {
		if now.Before(entry.ExpiresAt) {
			cloned := cloneUpstreamResponse(&entry.Response)
			cloned.Cached = true
			return cloned
		}
		upstreamGraphRAM.Invalidate(cacheKey)
	}
	if db.Redis != nil {
		var resp ASNUpstreamGraphResponse
		if err := db.GetJSON(ctx, cacheKey, &resp); err == nil && resp.OriginASN > 0 {
			ttl := upstreamCacheTTL
			if resp.DataSource == upstreamSourceNone {
				ttl = upstreamEmptyCacheTTL
			}
			upstreamGraphRAM.Set(cacheKey, cachedUpstreamEntry{
				Response:  *cloneUpstreamResponse(&resp),
				ExpiresAt: now.Add(ttl),
			})
			resp.Cached = true
			return &resp
		}
	}
	return nil
}

func saveCachedUpstreamGraph(ctx context.Context, cacheKey string, resp *ASNUpstreamGraphResponse, broadcast bool) {
	if resp == nil {
		return
	}
	ttl := upstreamCacheTTL
	if resp.DataSource == upstreamSourceNone || len(resp.Edges) == 0 {
		ttl = upstreamEmptyCacheTTL
	}
	upstreamGraphRAM.Set(cacheKey, cachedUpstreamEntry{
		Response:  *cloneUpstreamResponse(resp),
		ExpiresAt: time.Now().UTC().Add(ttl),
	})
	if db.Redis != nil {
		if err := db.SetJSON(ctx, cacheKey, *resp, ttl); err != nil {
			logger.WarnF(ctx, "[NetTools] persist upstream graph cache %s failed: %v", cacheKey, err)
		} else if broadcast {
			if pubErr := db.Redis.Publish(ctx, db.PrefixedKey(upstreamInvalidationChan), cacheKey).Err(); pubErr != nil {
				logger.WarnF(ctx, "[NetTools] publish upstream graph invalidation failed: %v", pubErr)
			}
		}
	}
}

func cloneUpstreamResponse(src *ASNUpstreamGraphResponse) *ASNUpstreamGraphResponse {
	if src == nil {
		return nil
	}
	copied := *src
	copied.Nodes = make([]ASUpstreamNode, len(src.Nodes))
	for i := range src.Nodes {
		copied.Nodes[i] = src.Nodes[i]
		if src.Nodes[i].Tags != nil {
			copied.Nodes[i].Tags = append([]string(nil), src.Nodes[i].Tags...)
		}
	}
	copied.Edges = make([]ASUpstreamEdge, len(src.Edges))
	copy(copied.Edges, src.Edges)
	return &copied
}

func pickUpstreamSamplePrefix(asn uint32, preferredPrefix string) string {
	trimmed := strings.TrimSpace(preferredPrefix)
	if trimmed != "" {
		if parsed, err := netip.ParsePrefix(trimmed); err == nil {
			return parsed.Masked().String()
		}
	}
	for _, fam := range []string{prefixFamilyIPv4, prefixFamilyIPv6} {
		records, _ := netintel.ListASNPrefixes(asn, fam, 1, upstreamPrefixScanLimit)
		if len(records) == 0 {
			continue
		}
		best := records[0]
		for _, rec := range records[1:] {
			if rec.Hits > best.Hits {
				best = rec
			}
		}
		if strings.TrimSpace(best.CIDR) != "" {
			return strings.TrimSpace(best.CIDR)
		}
	}
	return ""
}
