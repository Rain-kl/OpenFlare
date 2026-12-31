// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/stretchr/testify/require"
)

func TestResolveCacheAdvancedJSONValidationAndSecretHandling(t *testing.T) {
	// Valid cache key + signed URL configuration.
	raw, err := resolveCacheAdvancedJSON(&CacheAdvancedInput{
		CacheKey: &CacheKeyInput{
			QueryMode:        "ignore_list",
			QueryParams:      []string{"utm_*", "fbclid", "fbclid"},
			ExtraVaryHeaders: []string{"X-Device-Class", "x-device-class"},
		},
		SignedURL: &SignedURLInput{
			Enabled:      true,
			Secret:       "0123456789abcdef0123456789abcdef",
			Paths:        []string{"/downloads/"},
			SignParam:    "sig",
			ExpiresParam: "exp",
			BindClientIP: true,
			ClockSkewSec: 30,
		},
	}, "{}")
	require.NoError(t, err)

	initial, err := edgeconfig.DecodeStoredRouteCacheAdvanced(raw)
	require.NoError(t, err)
	view := buildCacheAdvancedView(initial)
	require.Equal(t, edgeconfig.CacheQueryModeIgnoreList, view.CacheKey.QueryMode)
	require.Equal(t, []string{"utm_*", "fbclid"}, view.CacheKey.QueryParams)
	require.Equal(t, []string{"x-device-class"}, view.CacheKey.ExtraVaryHeaders)
	require.True(t, view.SignedURL.Enabled)
	require.True(t, view.SignedURL.HasSecret)
	require.Equal(t, "sig", view.SignedURL.SignParam)
	require.Equal(t, "exp", view.SignedURL.ExpiresParam)
	require.True(t, view.SignedURL.BindClientIP)
	require.Equal(t, 30, view.SignedURL.ClockSkewSec)

	// Partial update preserves omitted sub-config and existing HMAC secret.
	partialCK, err := resolveCacheAdvancedJSON(&CacheAdvancedInput{
		CacheKey: &CacheKeyInput{
			QueryMode:   "ignore_all",
			QueryParams: []string{},
		},
	}, raw)
	require.NoError(t, err)
	partialCKDecoded, err := edgeconfig.DecodeStoredRouteCacheAdvanced(partialCK)
	require.NoError(t, err)
	require.Equal(t, edgeconfig.CacheQueryModeIgnoreAll, partialCKDecoded.CacheKey.QueryMode)
	require.NotNil(t, partialCKDecoded.SignedURL)
	require.True(t, partialCKDecoded.SignedURL.Enabled)
	require.Equal(t, "0123456789abcdef0123456789abcdef", partialCKDecoded.SignedURL.Secret)

	// Preserves existing secret when blank on update and keeps cache_key.
	updated, err := resolveCacheAdvancedJSON(&CacheAdvancedInput{
		SignedURL: &SignedURLInput{
			Enabled: true,
			Secret:  "",
			Paths:   []string{"/media/"},
		},
	}, raw)
	require.NoError(t, err)
	decoded, err := edgeconfig.DecodeStoredRouteCacheAdvanced(updated)
	require.NoError(t, err)
	require.Equal(t, "0123456789abcdef0123456789abcdef", decoded.SignedURL.Secret)
	require.NotNil(t, decoded.CacheKey)
	require.Equal(t, edgeconfig.CacheQueryModeIgnoreList, decoded.CacheKey.QueryMode)

	// Disabling signed URL clears the stored secret.
	disabled, err := resolveCacheAdvancedJSON(&CacheAdvancedInput{
		SignedURL: &SignedURLInput{Enabled: false},
	}, updated)
	require.NoError(t, err)
	cleared, err := edgeconfig.DecodeStoredRouteCacheAdvanced(disabled)
	require.NoError(t, err)
	require.Empty(t, cleared.SignedURL.Secret)
	require.False(t, buildCacheAdvancedView(cleared).SignedURL.HasSecret)

	// Rejects invalid/forbidden inputs.
	for _, bad := range []*CacheAdvancedInput{
		{CacheKey: &CacheKeyInput{QueryMode: "bogus"}},
		{CacheKey: &CacheKeyInput{QueryMode: "ignore_list", QueryParams: []string{}}},
		{CacheKey: &CacheKeyInput{QueryMode: "include_all", ExtraVaryHeaders: []string{"Cookie"}}},
		{CacheKey: &CacheKeyInput{QueryMode: "include_all", ExtraVaryHeaders: []string{"User-Agent"}}},
		{SignedURL: &SignedURLInput{Enabled: true, Secret: "short"}},
		{SignedURL: &SignedURLInput{Enabled: true, Secret: "0123456789abcdef", SignParam: "s", ExpiresParam: "s"}},
		{SignedURL: &SignedURLInput{Enabled: true, Secret: "0123456789abcdef", ClockSkewSec: 301}},
		{SignedURL: &SignedURLInput{Enabled: true, Secret: "0123456789abcdef", Paths: []string{"/a/../b"}}},
	} {
		_, err = resolveCacheAdvancedJSON(bad, "{}")
		require.Error(t, err, "%+v", bad)
	}
}
