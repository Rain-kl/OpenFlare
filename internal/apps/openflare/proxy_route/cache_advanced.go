// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
)

const (
	maxCacheQueryParams      = 64
	maxExtraVaryHeaders      = 8
	maxSignedURLPaths        = 32
	maxSignedURLClockSkewSec = 300
)

var (
	queryParamPattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]+\*?$`)
	signedParamPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	headerTokenPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
)

// CacheKeyInput configures flexible query-string normalization and extra allowed Vary headers.
type CacheKeyInput struct {
	QueryMode        string   `json:"query_mode,omitempty"`
	QueryParams      []string `json:"query_params,omitempty"`
	ExtraVaryHeaders []string `json:"extra_vary_headers,omitempty"`
}

// SignedURLInput configures edge-verified HMAC-SHA256 signed URL access control.
type SignedURLInput struct {
	Enabled      bool     `json:"enabled"`
	Secret       string   `json:"secret,omitempty"`
	Paths        []string `json:"paths,omitempty"`
	SignParam    string   `json:"sign_param,omitempty"`
	ExpiresParam string   `json:"expires_param,omitempty"`
	BindClientIP bool     `json:"bind_client_ip,omitempty"`
	ClockSkewSec int      `json:"clock_skew_sec,omitempty"`
}

// CacheAdvancedInput groups optional Phase 3 cache key and signed URL settings.
type CacheAdvancedInput struct {
	CacheKey  *CacheKeyInput  `json:"cache_key,omitempty"`
	SignedURL *SignedURLInput `json:"signed_url,omitempty"`
}

// SignedURLView exposes signed URL settings without ever returning the raw HMAC secret.
type SignedURLView struct {
	Enabled      bool     `json:"enabled"`
	HasSecret    bool     `json:"has_secret"`
	Paths        []string `json:"paths"`
	SignParam    string   `json:"sign_param"`
	ExpiresParam string   `json:"expires_param"`
	BindClientIP bool     `json:"bind_client_ip"`
	ClockSkewSec int      `json:"clock_skew_sec"`
}

// CacheAdvancedView is the API-safe projection of route cache advanced configuration.
type CacheAdvancedView struct {
	CacheKey  edgeconfig.RouteCacheKeyConfig `json:"cache_key"`
	SignedURL SignedURLView                  `json:"signed_url"`
}

func resolveCacheAdvancedJSON(input *CacheAdvancedInput, existingJSON string) (string, error) {
	existing, err := edgeconfig.DecodeStoredRouteCacheAdvanced(existingJSON)
	if err != nil {
		return "", err
	}
	if input == nil {
		return existingJSON, nil
	}
	out := existing

	if input.CacheKey != nil {
		ck, err := normalizeCacheKeyConfig(input.CacheKey)
		if err != nil {
			return "", err
		}
		out.CacheKey = ck
	}
	if input.SignedURL != nil {
		existingSecret := ""
		if existing.SignedURL != nil {
			existingSecret = existing.SignedURL.Secret
		}
		su, err := normalizeSignedURLConfig(input.SignedURL, existingSecret)
		if err != nil {
			return "", err
		}
		out.SignedURL = su
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func normalizeCacheKeyConfig(input *CacheKeyInput) (*edgeconfig.RouteCacheKeyConfig, error) {
	rawMode := strings.ToLower(strings.TrimSpace(input.QueryMode))
	switch rawMode {
	case "", edgeconfig.CacheQueryModeIncludeAll, edgeconfig.CacheQueryModeIgnoreAll,
		edgeconfig.CacheQueryModeIgnoreList, edgeconfig.CacheQueryModeIncludeList:
	default:
		return nil, badRequestError(errProxyRouteCacheQueryMode)
	}
	mode := edgeconfig.NormalizeCacheQueryMode(rawMode)
	params, err := normalizeQueryParamPatterns(input.QueryParams)
	if err != nil {
		return nil, err
	}
	if (mode == edgeconfig.CacheQueryModeIgnoreList || mode == edgeconfig.CacheQueryModeIncludeList) && len(params) == 0 {
		return nil, badRequestError(errProxyRouteCacheQueryParamsReq)
	}
	if mode == edgeconfig.CacheQueryModeIncludeAll || mode == edgeconfig.CacheQueryModeIgnoreAll {
		params = []string{}
	}
	headers, err := normalizeExtraVaryHeaders(input.ExtraVaryHeaders)
	if err != nil {
		return nil, err
	}
	if mode == edgeconfig.CacheQueryModeIncludeAll && len(params) == 0 && len(headers) == 0 {
		return nil, nil
	}
	return &edgeconfig.RouteCacheKeyConfig{
		QueryMode:        mode,
		QueryParams:      params,
		ExtraVaryHeaders: headers,
	}, nil
}

func normalizeQueryParamPatterns(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, entry := range raw {
		item := strings.TrimSpace(entry)
		if item == "" {
			continue
		}
		if !queryParamPattern.MatchString(item) || len(item) > 64 {
			return nil, badRequestError(errProxyRouteCacheQueryParam)
		}
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	if len(out) > maxCacheQueryParams {
		return nil, badRequestError(errProxyRouteCacheQueryParam)
	}
	return out, nil
}

func normalizeExtraVaryHeaders(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, entry := range raw {
		item := strings.ToLower(strings.TrimSpace(entry))
		if item == "" {
			continue
		}
		if edgeconfig.IsForbiddenExtraVaryHeader(item) || !headerTokenPattern.MatchString(item) || len(item) > 64 {
			return nil, badRequestError(errProxyRouteCacheExtraVary)
		}
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	if len(out) > maxExtraVaryHeaders {
		return nil, badRequestError(errProxyRouteCacheExtraVary)
	}
	return out, nil
}

func normalizeSignedURLConfig(input *SignedURLInput, existingSecret string) (*edgeconfig.RouteSignedURLConfig, error) {
	if !input.Enabled {
		return &edgeconfig.RouteSignedURLConfig{
			Enabled:      false,
			Paths:        []string{},
			SignParam:    edgeconfig.DefaultSignedURLSignParam,
			ExpiresParam: edgeconfig.DefaultSignedURLExpiresParam,
		}, nil
	}
	secret := strings.TrimSpace(input.Secret)
	if secret == "" {
		secret = existingSecret
	}
	if !edgeconfig.ValidSignedURLSecret(secret) {
		return nil, badRequestError(errProxyRouteSignedURLSecret)
	}
	paths, err := normalizeCacheScopePaths(input.Paths, false, "")
	if err != nil {
		return nil, err
	}
	if len(paths) > maxSignedURLPaths {
		return nil, badRequestError(errProxyRouteCachePath)
	}
	signParam := strings.TrimSpace(input.SignParam)
	if signParam == "" {
		signParam = edgeconfig.DefaultSignedURLSignParam
	}
	expiresParam := strings.TrimSpace(input.ExpiresParam)
	if expiresParam == "" {
		expiresParam = edgeconfig.DefaultSignedURLExpiresParam
	}
	if !signedParamPattern.MatchString(signParam) || !signedParamPattern.MatchString(expiresParam) || signParam == expiresParam {
		return nil, badRequestError(errProxyRouteSignedURLParams)
	}
	if input.ClockSkewSec < 0 || input.ClockSkewSec > maxSignedURLClockSkewSec {
		return nil, badRequestError(errProxyRouteSignedURLSkew)
	}
	return &edgeconfig.RouteSignedURLConfig{
		Enabled:      true,
		Secret:       secret,
		Paths:        paths,
		SignParam:    signParam,
		ExpiresParam: expiresParam,
		BindClientIP: input.BindClientIP,
		ClockSkewSec: input.ClockSkewSec,
	}, nil
}

func buildCacheAdvancedView(decoded edgeconfig.RouteCacheAdvanced) *CacheAdvancedView {
	ck := edgeconfig.RouteCacheKeyConfig{
		QueryMode:        edgeconfig.CacheQueryModeIncludeAll,
		QueryParams:      []string{},
		ExtraVaryHeaders: []string{},
	}
	if decoded.CacheKey != nil {
		ck.QueryMode = edgeconfig.NormalizeCacheQueryMode(decoded.CacheKey.QueryMode)
		if decoded.CacheKey.QueryParams != nil {
			ck.QueryParams = decoded.CacheKey.QueryParams
		}
		if decoded.CacheKey.ExtraVaryHeaders != nil {
			ck.ExtraVaryHeaders = decoded.CacheKey.ExtraVaryHeaders
		}
	}
	su := SignedURLView{
		Enabled:      false,
		HasSecret:    false,
		Paths:        []string{},
		SignParam:    edgeconfig.DefaultSignedURLSignParam,
		ExpiresParam: edgeconfig.DefaultSignedURLExpiresParam,
	}
	if decoded.SignedURL != nil {
		su.Enabled = decoded.SignedURL.Enabled
		su.HasSecret = decoded.SignedURL.Secret != ""
		if decoded.SignedURL.Paths != nil {
			su.Paths = decoded.SignedURL.Paths
		}
		if decoded.SignedURL.SignParam != "" {
			su.SignParam = decoded.SignedURL.SignParam
		}
		if decoded.SignedURL.ExpiresParam != "" {
			su.ExpiresParam = decoded.SignedURL.ExpiresParam
		}
		su.BindClientIP = decoded.SignedURL.BindClientIP
		su.ClockSkewSec = decoded.SignedURL.ClockSkewSec
	}
	return &CacheAdvancedView{CacheKey: ck, SignedURL: su}
}
