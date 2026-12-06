// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package edgeconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizationAndDecodingHelpers(t *testing.T) {
	assert.Equal(t, UpstreamTypeTunnel, NormalizeUpstreamType(" TUNNEL "))
	assert.Equal(t, UpstreamTypePages, NormalizeUpstreamType("Pages"))
	assert.Equal(t, UpstreamTypeDirect, NormalizeUpstreamType("unknown"))

	assert.Equal(t, TunnelTargetProtocolHTTPS, NormalizeTunnelTargetProtocol(" HTTPS "))
	assert.Equal(t, TunnelTargetProtocolTCP, NormalizeTunnelTargetProtocol("tcp"))
	assert.Equal(t, TunnelTargetProtocolHTTP, NormalizeTunnelTargetProtocol(""))

	rules, err := DecodeStoredCacheRules(`[" /a ", "", " /b "]`)
	require.NoError(t, err)
	assert.Equal(t, []string{"/a", "/b"}, rules)

	upstreams, err := DecodeStoredUpstreams("", "https://origin.example.com")
	require.NoError(t, err)
	assert.Equal(t, []string{"https://origin.example.com"}, upstreams)

	upstreams, err = DecodeStoredUpstreams(`[" https://a.internal ", "https://b.internal", "https://a.internal"]`, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"https://a.internal", "https://b.internal"}, upstreams)

	_, err = DecodeStoredUpstreams(`["  "]`, "")
	require.Error(t, err)

	headers, err := DecodeStoredCustomHeaders(`[{"key":"X-Test","value":"1"}]`)
	require.NoError(t, err)
	assert.Equal(t, []CustomHeader{{Key: "X-Test", Value: "1"}}, headers)
}
