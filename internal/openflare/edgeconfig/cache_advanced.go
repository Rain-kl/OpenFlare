// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package edgeconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

const (
	// CacheQueryModeIncludeAll keeps all query parameters in the cache key (default).
	CacheQueryModeIncludeAll = "include_all"
	// CacheQueryModeIgnoreAll omits all query parameters from the cache key.
	CacheQueryModeIgnoreAll = "ignore_all"
	// CacheQueryModeIgnoreList omits configured query parameter names or prefix* patterns from the cache key.
	CacheQueryModeIgnoreList = "ignore_list"
	// CacheQueryModeIncludeList retains only configured query parameter names or prefix* patterns in the cache key.
	CacheQueryModeIncludeList = "include_list"

	// DefaultSignedURLSignParam is the default query parameter carrying the HMAC-SHA256 hex digest.
	DefaultSignedURLSignParam = "sign"
	// DefaultSignedURLExpiresParam is the default query parameter carrying the Unix expiration timestamp.
	DefaultSignedURLExpiresParam = "expires"

	pingoraCacheAdvancedCapability = "site-cache-advanced-v1"
)

// RouteCacheKeyConfig controls query parameter normalization and extra allowed Vary headers.
type RouteCacheKeyConfig struct {
	QueryMode        string   `json:"query_mode,omitempty"`
	QueryParams      []string `json:"query_params,omitempty"`
	ExtraVaryHeaders []string `json:"extra_vary_headers,omitempty"`
}

// RouteSignedURLConfig defines edge-verified HMAC-SHA256 signed URL protection for a route.
type RouteSignedURLConfig struct {
	Enabled      bool     `json:"enabled"`
	Secret       string   `json:"secret,omitempty"`
	Paths        []string `json:"paths,omitempty"`
	SignParam    string   `json:"sign_param,omitempty"`
	ExpiresParam string   `json:"expires_param,omitempty"`
	BindClientIP bool     `json:"bind_client_ip,omitempty"`
	ClockSkewSec int      `json:"clock_skew_sec,omitempty"`
}

// RouteCacheAdvanced groups flexible cache key and signed URL configuration stored per route.
type RouteCacheAdvanced struct {
	CacheKey  *RouteCacheKeyConfig  `json:"cache_key,omitempty"`
	SignedURL *RouteSignedURLConfig `json:"signed_url,omitempty"`
}

// NormalizeCacheQueryMode maps empty or unknown query mode values to include_all.
func NormalizeCacheQueryMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case CacheQueryModeIgnoreAll:
		return CacheQueryModeIgnoreAll
	case CacheQueryModeIgnoreList:
		return CacheQueryModeIgnoreList
	case CacheQueryModeIncludeList:
		return CacheQueryModeIncludeList
	default:
		return CacheQueryModeIncludeAll
	}
}

// IsForbiddenExtraVaryHeader reports whether a header name must never be allowed via extra_vary_headers.
func IsForbiddenExtraVaryHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "*", "cookie", "authorization", "proxy-authorization",
		"x-real-ip", "x-forwarded-for", "forwarded", "user-agent":
		return true
	default:
		return false
	}
}

// ValidSignedURLSecret validates the same byte limits as the edge verifier.
func ValidSignedURLSecret(secret string) bool {
	return len(secret) >= 16 && len(secret) <= 256 && !strings.ContainsAny(secret, " \t\r\n\v\f")
}

// DecodeStoredRouteCacheAdvanced rejects damaged records instead of silently dropping access checks.
func DecodeStoredRouteCacheAdvanced(raw string) (RouteCacheAdvanced, error) {
	invalid := errors.New("invalid stored cache and signed URL settings")
	var stored *struct {
		CacheKey  *RouteCacheKeyConfig `json:"cache_key"`
		SignedURL json.RawMessage      `json:"signed_url"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !json.Valid([]byte(raw)) || decoder.Decode(&stored) != nil || stored == nil {
		return RouteCacheAdvanced{}, invalid
	}
	out := RouteCacheAdvanced{CacheKey: stored.CacheKey}
	if stored.SignedURL != nil {
		// An absent section is valid. A present one must explicitly enable or disable signing.
		var signed struct {
			RouteSignedURLConfig
			Enabled *bool `json:"enabled"`
		}
		decoder = json.NewDecoder(bytes.NewReader(stored.SignedURL))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&signed) != nil || signed.Enabled == nil ||
			(*signed.Enabled && !ValidSignedURLSecret(signed.Secret)) {
			return RouteCacheAdvanced{}, invalid
		}
		out.SignedURL = &signed.RouteSignedURLConfig
		out.SignedURL.Enabled = *signed.Enabled
	}
	return out, nil
}

// EffectiveRouteCacheAdvanced filters route cache advanced config to features active for this route.
func EffectiveRouteCacheAdvanced(cacheEnabled bool, adv RouteCacheAdvanced) *RouteCacheAdvanced {
	var out RouteCacheAdvanced
	if cacheEnabled && adv.CacheKey != nil {
		mode := NormalizeCacheQueryMode(adv.CacheKey.QueryMode)
		if mode != CacheQueryModeIncludeAll || len(adv.CacheKey.QueryParams) > 0 || len(adv.CacheKey.ExtraVaryHeaders) > 0 {
			out.CacheKey = adv.CacheKey
		}
	}
	if adv.SignedURL != nil && adv.SignedURL.Enabled {
		out.SignedURL = adv.SignedURL
	}
	if out.CacheKey == nil && out.SignedURL == nil {
		return nil
	}
	return &out
}

// HasCacheAdvancedFeatures reports whether a route activates non-default cache key or signed URL settings.
func HasCacheAdvancedFeatures(cacheEnabled bool, adv *RouteCacheAdvanced) bool {
	if adv == nil {
		return false
	}
	return EffectiveRouteCacheAdvanced(cacheEnabled, *adv) != nil
}
