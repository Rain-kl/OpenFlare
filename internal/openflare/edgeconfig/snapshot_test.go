// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package edgeconfig

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPublishedSnapshotPreservesRawFieldsAndLimitsKeyScope(t *testing.T) {
	const snapshot = `{"revision":1e3,"routes":[` +
		`{"enabled":true,"domain_cert_ids":[1]},` +
		`{"enabled":true,"enable_https":true,"domain_cert_ids":[0,2,2]},` +
		`{"enabled":false,"enable_https":true,"domain_cert_ids":[3]}]}`
	const files = `[
		{"path":"1.crt","content":"one"},
		{"path":"2.crt","content":"previous"},
		{"path":"2.crt","content":" two\n"},
		{"path":"2.key","content":"unused"}
	]`

	body, err := Encode(snapshot, files)
	require.NoError(t, err)
	var envelope Envelope
	require.NoError(t, json.Unmarshal([]byte(body), &envelope))
	require.Equal(t, snapshot, string(envelope.Snapshot))
	require.NotContains(t, body, "unused")
	require.Equal(t, map[string]CertificateAsset{
		"1": {CertPEM: "one\n", CertSHA256: CertificatePEMDigest("one")},
		"2": {CertPEM: "two\n", CertSHA256: CertificatePEMDigest("two")},
	}, envelope.Assets.Certificates)

	// A published certificate is not by itself permission to fetch the key.
	allowed, err := ActiveCertificateDigests(snapshot, files)
	require.NoError(t, err)
	require.Equal(t, map[uint]string{2: CertificatePEMDigest("two")}, allowed)
}

func TestSiteOIDCOriginValidation(t *testing.T) {
	origin, err := SiteOIDCOrigin("https://panel.example.com:9443/")
	require.NoError(t, err)
	require.Equal(t, "https://panel.example.com:9443", origin)
	origin, err = SiteOIDCOrigin("https://panel.example.com:443")
	require.NoError(t, err)
	require.Equal(t, "https://panel.example.com", origin)
	for _, invalid := range []string{
		"",
		"http://panel.example.com",
		"https://a.example.com,https://b.example.com",
		"https://panel.example.com:0",
		"https://panel.example.com:99999",
		"https://panel.example.com:",
		"https://panel.example.com/path",
		"https://user:pass@panel.example.com",
		"https://panel.example.com\\evil",
		"https://panel.example.com\x00",
	} {
		_, err := SiteOIDCOrigin(invalid)
		require.Error(t, err, "expected invalid origin: %q", invalid)
	}
}

func TestSiteOIDCCapabilityAfterPerformanceRules(t *testing.T) {
	const snapshot = `{"routes":[{"id":1,"performance":{"rules":[{}]}},{"id":2,"site_oidc_url":"https://console.example.org/api/v1/site-auth"}]}`
	body, err := Encode(snapshot, `[]`)
	require.NoError(t, err)
	var env Envelope
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.Contains(t, env.RequiredCapabilities, "site-performance-v2")
	require.Contains(t, env.RequiredCapabilities, "site-oidc-v1")
}

func TestEncodeAddsSitePerformanceCapabilityForOverrides(t *testing.T) {
	const withoutOverride = `{"routes":[{"id":1,"enabled":true}]}`
	body, err := Encode(withoutOverride, `[]`)
	require.NoError(t, err)
	var env Envelope
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.NotContains(t, env.RequiredCapabilities, "site-performance-v1")
	require.NotContains(t, env.RequiredCapabilities, "site-performance-v2")

	const withOverride = `{"routes":[{"id":1,"enabled":true,"performance":{"max_retries":2,"read_timeout":0,"gzip_enabled":false}},{"id":2,"enabled":true}]}`
	body, err = Encode(withOverride, `[]`)
	require.NoError(t, err)
	env = Envelope{}
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.Contains(t, env.RequiredCapabilities, "site-performance-v1")
	require.NotContains(t, env.RequiredCapabilities, "site-performance-v2")
	require.Equal(t, withOverride, string(env.Snapshot))

	const withEmptyRules = `{"routes":[{"id":1,"enabled":true,"performance":{"max_retries":2,"rules":[]}}]}`
	body, err = Encode(withEmptyRules, `[]`)
	require.NoError(t, err)
	env = Envelope{}
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.Contains(t, env.RequiredCapabilities, "site-performance-v1")
	require.NotContains(t, env.RequiredCapabilities, "site-performance-v2")

	const withRules = `{"routes":[{"id":1,"enabled":true,"performance":{"max_retries":2}},{"id":2,"enabled":true,"performance":{"rules":[{"phase":"response","match":{"content_type":"text/event-stream"},"settings":{"gzip_enabled":false,"cache_no_store":true,"flush_immediately":true,"response_body_timeout":90}}]}}]}`
	body, err = Encode(withRules, `[]`)
	require.NoError(t, err)
	env = Envelope{}
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.Contains(t, env.RequiredCapabilities, "site-performance-v1")
	require.Contains(t, env.RequiredCapabilities, "site-performance-v2")
	require.Equal(t, withRules, string(env.Snapshot))
}

func TestEncodeAddsSiteCacheScopeCapabilityWhenConfigured(t *testing.T) {
	const defaultScope = `{"routes":[{"id":1,"enabled":true,"cache_enabled":true,"cache_policy":"static"}]}`
	body, err := Encode(defaultScope, `[]`)
	require.NoError(t, err)
	var env Envelope
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.NotContains(t, env.RequiredCapabilities, "site-cache-scope-v1")

	for _, snapshot := range []string{
		`{"routes":[{"id":1,"enabled":true,"cache_enabled":true,"cache_share_scope":"public_paths","cache_public_paths":["/assets/"]}]}`,
		`{"routes":[{"id":1,"enabled":true,"cache_enabled":true,"cache_share_scope":"edge_protected"}]}`,
		`{"routes":[{"id":1,"enabled":true,"cache_enabled":true,"cache_exclude_paths":["/private/"]}]}`,
	} {
		body, err = Encode(snapshot, `[]`)
		require.NoError(t, err)
		env = Envelope{}
		require.NoError(t, json.Unmarshal([]byte(body), &env))
		require.Contains(t, env.RequiredCapabilities, "site-cache-scope-v1")
	}

	const disabledRoute = `{"routes":[{"id":1,"enabled":true,"cache_enabled":false,"cache_share_scope":"public_paths","cache_public_paths":["/assets/"]}]}`
	body, err = Encode(disabledRoute, `[]`)
	require.NoError(t, err)
	env = Envelope{}
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.NotContains(t, env.RequiredCapabilities, "site-cache-scope-v1")

	const routeDisabled = `{"routes":[{"id":1,"enabled":false,"cache_enabled":true,"cache_share_scope":"public_paths","cache_public_paths":["/assets/"]}]}`
	body, err = Encode(routeDisabled, `[]`)
	require.NoError(t, err)
	env = Envelope{}
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.NotContains(t, env.RequiredCapabilities, "site-cache-scope-v1")
}

func TestEncodeAddsSiteCacheAdvancedCapabilityWhenConfigured(t *testing.T) {
	const signedOnly = `{"routes":[{"id":1,"enabled":true,"cache_enabled":false,"cache_advanced":{"signed_url":{"enabled":true,"secret":"0123456789abcdef0123456789abcdef"}}}]}`
	body, err := Encode(signedOnly, `[]`)
	require.NoError(t, err)
	var env Envelope
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.Contains(t, env.RequiredCapabilities, "site-cache-advanced-v1")

	const queryIgnore = `{"routes":[{"id":1,"enabled":true,"cache_enabled":true,"cache_advanced":{"cache_key":{"query_mode":"ignore_all"}}}]}`
	body, err = Encode(queryIgnore, `[]`)
	require.NoError(t, err)
	env = Envelope{}
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.Contains(t, env.RequiredCapabilities, "site-cache-advanced-v1")

	const disabledRoute = `{"routes":[{"id":1,"enabled":false,"cache_enabled":true,"cache_advanced":{"cache_key":{"query_mode":"ignore_all"}}}]}`
	body, err = Encode(disabledRoute, `[]`)
	require.NoError(t, err)
	env = Envelope{}
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.NotContains(t, env.RequiredCapabilities, "site-cache-advanced-v1")

	const cacheDisabledQueryOnly = `{"routes":[{"id":1,"enabled":true,"cache_enabled":false,"cache_advanced":{"cache_key":{"query_mode":"ignore_all"}}}]}`
	body, err = Encode(cacheDisabledQueryOnly, `[]`)
	require.NoError(t, err)
	env = Envelope{}
	require.NoError(t, json.Unmarshal([]byte(body), &env))
	require.NotContains(t, env.RequiredCapabilities, "site-cache-advanced-v1")
}
