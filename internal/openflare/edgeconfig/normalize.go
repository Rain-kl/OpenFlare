// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package edgeconfig

import (
	"encoding/json"
	"errors"
	"strings"
)

// Upstream and tunnel target protocol values shared between control-plane storage and compiled snapshots.
const (
	UpstreamTypeDirect  = "direct"
	UpstreamTypeTunnel  = "tunnel"
	UpstreamTypePages   = "pages"
	UpstreamTypeCompute = "compute"

	TunnelTargetProtocolHTTP  = "http"
	TunnelTargetProtocolHTTPS = "https"
	TunnelTargetProtocolTCP   = "tcp"

	// CacheShareScopeOriginExplicit caches only responses explicitly declaring public or s-maxage.
	CacheShareScopeOriginExplicit = "origin_explicit"
	// CacheShareScopePublicPaths allows sharing static assets under admin-confirmed public path prefixes.
	CacheShareScopePublicPaths = "public_paths"
	// CacheShareScopeEdgeProtected allows sharing identical assets protected by Edge WAF or authentication rules.
	CacheShareScopeEdgeProtected = "edge_protected"
)

// NormalizeCacheShareScope maps stored or wire share scopes to canonical values.
func NormalizeCacheShareScope(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case CacheShareScopePublicPaths:
		return CacheShareScopePublicPaths
	case CacheShareScopeEdgeProtected:
		return CacheShareScopeEdgeProtected
	default:
		return CacheShareScopeOriginExplicit
	}
}

// NormalizeUpstreamType maps raw upstream types to supported route modes.
func NormalizeUpstreamType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case UpstreamTypeTunnel:
		return UpstreamTypeTunnel
	case UpstreamTypePages:
		return UpstreamTypePages
	case UpstreamTypeCompute:
		return UpstreamTypeCompute
	default:
		return UpstreamTypeDirect
	}
}

// NormalizeTunnelTargetProtocol maps raw tunnel target protocol values to http, https, or tcp.
func NormalizeTunnelTargetProtocol(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case TunnelTargetProtocolHTTPS:
		return TunnelTargetProtocolHTTPS
	case TunnelTargetProtocolTCP:
		return TunnelTargetProtocolTCP
	default:
		return TunnelTargetProtocolHTTP
	}
}

func decodeStoredStringList(raw, errMsg string) ([]string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return []string{}, nil
	}
	var items []string
	if err := json.Unmarshal([]byte(text), &items); err != nil {
		return nil, errors.New(errMsg)
	}
	normalized := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		normalized = append(normalized, trimmed)
	}
	return normalized, nil
}

// DecodeStoredCacheRules parses persisted JSON cache rules, trimming blanks and discarding empty entries.
func DecodeStoredCacheRules(raw string) ([]string, error) {
	return decodeStoredStringList(raw, "cache_rules payload is invalid")
}

// DecodeStoredCachePublicPaths parses persisted JSON public cache path prefixes.
func DecodeStoredCachePublicPaths(raw string) ([]string, error) {
	return decodeStoredStringList(raw, "cache_public_paths payload is invalid")
}

// DecodeStoredCacheExcludePaths parses persisted JSON excluded cache path prefixes.
func DecodeStoredCacheExcludePaths(raw string) ([]string, error) {
	return decodeStoredStringList(raw, "cache_exclude_paths payload is invalid")
}

// DecodeStoredUpstreams parses persisted upstream JSON arrays and falls back to fallbackOriginURL when empty.
func DecodeStoredUpstreams(raw, fallbackOriginURL string) ([]string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return DedupeUpstreams(fallbackOriginURL, nil)
	}
	var upstreams []string
	if err := json.Unmarshal([]byte(text), &upstreams); err != nil {
		return nil, errors.New("upstreams payload is invalid")
	}
	return DedupeUpstreams(fallbackOriginURL, upstreams)
}

// DedupeUpstreams trims, deduplicates, and preserves order for persisted route upstream lists.
func DedupeUpstreams(fallbackOriginURL string, upstreams []string) ([]string, error) {
	candidates := upstreams
	if len(candidates) == 0 {
		candidates = []string{fallbackOriginURL}
	}
	normalized := make([]string, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, item := range candidates {
		value := strings.TrimSpace(item)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		normalized = append(normalized, value)
	}
	if len(normalized) == 0 {
		return nil, errors.New("upstream is required")
	}
	return normalized, nil
}

// DecodeStoredCustomHeaders parses persisted custom header JSON arrays.
func DecodeStoredCustomHeaders(raw string) ([]CustomHeader, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return []CustomHeader{}, nil
	}
	var headers []CustomHeader
	if err := json.Unmarshal([]byte(text), &headers); err != nil {
		return nil, errors.New("custom_headers payload is invalid")
	}
	return headers, nil
}
