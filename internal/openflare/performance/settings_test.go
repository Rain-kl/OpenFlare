// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package performance

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPolicyDefaultsAndValidation(t *testing.T) {
	defaults, err := Normalize(nil)
	require.NoError(t, err)
	require.Equal(t, 1, defaults["threads"])
	require.Equal(t, 128, defaults["upstream_keepalive_pool_size"])
	require.Equal(t, false, defaults["verify_cert"])
	require.Equal(t, false, defaults["verify_hostname"])
	require.Equal(t, 400, defaults["h1_idle_timeout"])
	require.Equal(t, true, defaults["cache_enabled"])
	require.Equal(t, true, defaults["cache_distributed_enabled"])
	require.Equal(t, 0, defaults["ofc_memory_capacity_mib"])
	require.Equal(t, 500, defaults["ofc_disk_capacity_mib"])
	require.Equal(t, 128, defaults["ofc_disk_reserve_mib"])

	resolved, err := Decode(`{"threads_auto":true,"read_timeout":0,"work_stealing":false,"cache_distributed_enabled":false}`)
	require.NoError(t, err)
	require.Equal(t, true, resolved["threads_auto"])
	require.Equal(t, 0, resolved["read_timeout"])
	require.Equal(t, false, resolved["work_stealing"])
	require.Equal(t, false, resolved["cache_distributed_enabled"])

	custom, err := Decode(`{"ofc_disk_capacity_mib":256,"ofc_archive_capacity_mib":64,"cache_max_object_mib":32}`)
	require.NoError(t, err)
	require.Equal(t, 256, custom["ofc_disk_capacity_mib"])
	_, hasArchive := custom["ofc_archive_capacity_mib"]
	require.False(t, hasArchive)
	require.Equal(t, 32, custom["cache_max_object_mib"])

	strictTLS, err := Decode(`{"verify_cert":true,"verify_hostname":true}`)
	require.NoError(t, err)
	require.Equal(t, true, strictTLS["verify_cert"])
	require.Equal(t, true, strictTLS["verify_hostname"])

	certDisabled, err := Decode(`{"verify_cert":false}`)
	require.NoError(t, err)
	require.Equal(t, false, certDisabled["verify_cert"])
	require.Equal(t, false, certDisabled["verify_hostname"])

	for _, body := range []string{
		`{"threads":0}`,
		`{"threads":null}`,
		`{"threads_auto":"true"}`,
		`{"verify_hostname":true}`,
		`{"verify_cert":false,"verify_hostname":true}`,
		`{"max_frame_size":16777216}`,
		`{"upstream_alpn":"h3"}`,
		`{"cache_disk_capacity_mib":256}`,
		`{"cache_distributed_enabled":"false"}`,
		`{"ofc_memory_capacity_mib":513}`,
		`{"ofc_disk_capacity_mib":4097}`,
		`{"ofc_disk_reserve_mib":1048577}`,
		`{"unknown":1}`,
	} {
		t.Run(body, func(t *testing.T) {
			_, err := Decode(body)
			require.Error(t, err)
		})
	}
}

func TestSiteParametersAndSparseNormalization(t *testing.T) {
	defaults, err := Normalize(nil)
	require.NoError(t, err)
	require.Equal(t, true, defaults["gzip_enabled"])
	require.Equal(t, 5, defaults["gzip_level"])
	require.Equal(t, 1024, defaults["gzip_min_length"])

	require.Len(t, SiteParameters, 16)
	keys := make([]string, len(SiteParameters))
	for i, parameter := range SiteParameters {
		keys[i] = parameter.Key
	}
	require.ElementsMatch(t, []string{
		"max_retries",
		"connection_timeout",
		"total_connection_timeout",
		"read_timeout",
		"write_timeout",
		"idle_timeout",
		"verify_cert",
		"verify_hostname",
		"upstream_alpn",
		"cache_distributed_enabled",
		"cache_max_object_mib",
		"cache_lock_wait_timeout",
		"cache_max_lock_retries",
		"gzip_enabled",
		"gzip_level",
		"gzip_min_length",
	}, keys)

	empty, err := NormalizeSite(nil)
	require.NoError(t, err)
	require.Empty(t, empty)

	// Explicit false and 0 must be preserved while omitted keys stay absent for per-field inheritance.
	raw := map[string]json.RawMessage{
		"max_retries":               json.RawMessage(`1`),
		"read_timeout":              json.RawMessage(`0`),
		"idle_timeout":              json.RawMessage(`0`),
		"verify_cert":               json.RawMessage(`false`),
		"cache_distributed_enabled": json.RawMessage(`false`),
		"cache_max_lock_retries":    json.RawMessage(`0`),
		"gzip_enabled":              json.RawMessage(`false`),
		"gzip_min_length":           json.RawMessage(`0`),
	}
	sparse, err := NormalizeSite(raw)
	require.NoError(t, err)
	require.Equal(t, Settings{
		"max_retries":               1,
		"read_timeout":              0,
		"idle_timeout":              0,
		"verify_cert":               false,
		"cache_distributed_enabled": false,
		"cache_max_lock_retries":    0,
		"gzip_enabled":              false,
		"gzip_min_length":           0,
	}, sparse)

	// Single-sided overrides are valid sparse entries when the partner field is inherited.
	hostnameOnly, err := NormalizeSite(map[string]json.RawMessage{"verify_hostname": json.RawMessage(`true`)})
	require.NoError(t, err)
	require.Equal(t, Settings{"verify_hostname": true}, hostnameOnly)

	connectOnly, err := NormalizeSite(map[string]json.RawMessage{"connection_timeout": json.RawMessage(`20`)})
	require.NoError(t, err)
	require.Equal(t, Settings{"connection_timeout": 20}, connectOnly)

	for _, invalid := range []map[string]json.RawMessage{
		{"threads": json.RawMessage(`2`)},
		{"cache_enabled": json.RawMessage(`false`)},
		{"ofc_disk_capacity_mib": json.RawMessage(`128`)},
		{"response_header_timeout": json.RawMessage(`180`)},
		{"response_body_timeout": json.RawMessage(`90`)},
		{"downstream_write_timeout": json.RawMessage(`60`)},
		{"upstream_identity": json.RawMessage(`true`)},
		{"cache_bypass": json.RawMessage(`true`)},
		{"cache_no_store": json.RawMessage(`true`)},
		{"flush_immediately": json.RawMessage(`true`)},
		{"max_retries": json.RawMessage(`0`)},
		{"max_retries": json.RawMessage(`17`)},
		{"gzip_level": json.RawMessage(`0`)},
		{"gzip_level": json.RawMessage(`10`)},
		{"gzip_min_length": json.RawMessage(`-1`)},
		{"gzip_min_length": json.RawMessage(`16777217`)},
		{"verify_cert": json.RawMessage(`false`), "verify_hostname": json.RawMessage(`true`)},
		{"connection_timeout": json.RawMessage(`10`), "total_connection_timeout": json.RawMessage(`5`)},
	} {
		_, err := NormalizeSite(invalid)
		require.Error(t, err)
	}
}

func TestSiteRuleParameterSchemas(t *testing.T) {
	require.Len(t, RuleParameters, len(SiteParameters)+7)
	ruleKeys := make([]string, len(RuleParameters))
	for i, parameter := range RuleParameters {
		ruleKeys[i] = parameter.Key
	}
	require.ElementsMatch(t, []string{
		"max_retries",
		"connection_timeout",
		"total_connection_timeout",
		"read_timeout",
		"write_timeout",
		"idle_timeout",
		"verify_cert",
		"verify_hostname",
		"upstream_alpn",
		"cache_distributed_enabled",
		"cache_max_object_mib",
		"cache_lock_wait_timeout",
		"cache_max_lock_retries",
		"gzip_enabled",
		"gzip_level",
		"gzip_min_length",
		"response_header_timeout",
		"response_body_timeout",
		"downstream_write_timeout",
		"upstream_identity",
		"cache_bypass",
		"cache_no_store",
		"flush_immediately",
	}, ruleKeys)

	require.Len(t, ResponseParameters, 7)
	respKeys := make([]string, len(ResponseParameters))
	for i, parameter := range ResponseParameters {
		respKeys[i] = parameter.Key
	}
	require.ElementsMatch(t, []string{
		"response_body_timeout",
		"downstream_write_timeout",
		"cache_no_store",
		"flush_immediately",
		"gzip_enabled",
		"gzip_level",
		"gzip_min_length",
	}, respKeys)
}

func mustSiteInput(t *testing.T, payload string) map[string]json.RawMessage {
	t.Helper()
	var input map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(payload), &input))
	return input
}

func TestNormalizeSiteRulesValidSparseAndCrossPhase(t *testing.T) {
	// Empty rules slice normalizes cleanly without emitting an empty rules key.
	emptyRules, err := NormalizeSite(mustSiteInput(t, `{"max_retries":2,"rules":[]}`))
	require.NoError(t, err)
	require.Equal(t, Settings{"max_retries": 2}, emptyRules)

	// Cross-phase policy combining base overrides, LLM/streaming preset shapes, sparse 0/false values, and match normalization.
	normalized, err := NormalizeSite(mustSiteInput(t, `{
		"max_retries": 2,
		"rules": [
			{
				"phase": "request",
				"match": {
					"method": "POST",
					"path_prefix": "/v1/",
					"header_name": "Accept",
					"header_value": "text/event-stream"
				},
				"settings": {
					"write_timeout": 60,
					"response_header_timeout": 180,
					"response_body_timeout": 0,
					"downstream_write_timeout": 0,
					"upstream_identity": true,
					"cache_bypass": true,
					"cache_no_store": false,
					"flush_immediately": false,
					"verify_hostname": true
				}
			},
			{
				"phase": "request",
				"match": {
					"path": "/v1/completions"
				},
				"settings": {
					"read_timeout": 120,
					"connection_timeout": 20,
					"upstream_alpn": "h2",
					"upstream_identity": false
				}
			},
			{
				"phase": "response",
				"match": {
					"content_type": "TEXT/EVENT-STREAM",
					"status": 200
				},
				"settings": {
					"gzip_enabled": false,
					"cache_no_store": true,
					"flush_immediately": true,
					"response_body_timeout": 90
				}
			},
			{
				"phase": "response",
				"match": {
					"content_type": "text/*",
					"method": "GET",
					"path_prefix": "/stream/",
					"header_name": "X-Stream",
					"header_value": "1"
				},
				"settings": {
					"gzip_level": 1,
					"gzip_min_length": 0,
					"downstream_write_timeout": 300
				}
			}
		]
	}`))
	require.NoError(t, err)

	encoded, err := json.Marshal(normalized)
	require.NoError(t, err)
	require.JSONEq(t, `{
		"max_retries": 2,
		"rules": [
			{
				"phase": "request",
				"match": {
					"method": "POST",
					"path_prefix": "/v1/",
					"header_name": "Accept",
					"header_value": "text/event-stream"
				},
				"settings": {
					"write_timeout": 60,
					"response_header_timeout": 180,
					"response_body_timeout": 0,
					"downstream_write_timeout": 0,
					"upstream_identity": true,
					"cache_bypass": true,
					"cache_no_store": false,
					"flush_immediately": false,
					"verify_hostname": true
				}
			},
			{
				"phase": "request",
				"match": {
					"path": "/v1/completions"
				},
				"settings": {
					"read_timeout": 120,
					"connection_timeout": 20,
					"upstream_alpn": "h2",
					"upstream_identity": false
				}
			},
			{
				"phase": "response",
				"match": {
					"content_type": "text/event-stream",
					"status": 200
				},
				"settings": {
					"gzip_enabled": false,
					"cache_no_store": true,
					"flush_immediately": true,
					"response_body_timeout": 90
				}
			},
			{
				"phase": "response",
				"match": {
					"content_type": "text/*",
					"method": "GET",
					"path_prefix": "/stream/",
					"header_name": "X-Stream",
					"header_value": "1"
				},
				"settings": {
					"gzip_level": 1,
					"gzip_min_length": 0,
					"downstream_write_timeout": 300
				}
			}
		]
	}`, string(encoded))

	// Exactly 32 rules is permitted.
	rules32 := make([]map[string]any, 32)
	for i := range rules32 {
		rules32[i] = map[string]any{
			"phase":    "request",
			"match":    map[string]any{"path": fmt.Sprintf("/r/%d", i)},
			"settings": map[string]any{"cache_bypass": true},
		}
	}
	raw32, err := json.Marshal(map[string]any{"rules": rules32})
	require.NoError(t, err)
	got32, err := NormalizeSite(mustSiteInput(t, string(raw32)))
	require.NoError(t, err)
	require.Len(t, got32["rules"], 32)
}

func TestNormalizeSiteRulesValidationErrors(t *testing.T) {
	rules33 := make([]map[string]any, 33)
	for i := range rules33 {
		rules33[i] = map[string]any{
			"phase":    "request",
			"match":    map[string]any{"path": fmt.Sprintf("/r/%d", i)},
			"settings": map[string]any{"cache_bypass": true},
		}
	}
	raw33, err := json.Marshal(map[string]any{"rules": rules33})
	require.NoError(t, err)

	invalidPayloads := []struct {
		name    string
		payload string
	}{
		{"rules_null", `{"rules":null}`},
		{"rules_not_array", `{"rules":{}}`},
		{"rules_over_limit", string(raw33)},
		{"rule_missing_settings", `{"rules":[{"phase":"request","match":{"path":"/a"}}]}`},
		{"rule_extra_field", `{"rules":[{"phase":"request","match":{"path":"/a"},"settings":{"cache_bypass":true},"extra":1}]}`},
		{"rule_empty_match", `{"rules":[{"phase":"request","match":{},"settings":{"cache_bypass":true}}]}`},
		{"rule_empty_settings", `{"rules":[{"phase":"request","match":{"path":"/a"},"settings":{}}]}`},
		{"invalid_phase", `{"rules":[{"phase":"upstream","match":{"path":"/a"},"settings":{"cache_bypass":true}}]}`},
		{"uppercase_phase", `{"rules":[{"phase":"REQUEST","match":{"path":"/a"},"settings":{"cache_bypass":true}}]}`},
		{"request_status_disallowed", `{"rules":[{"phase":"request","match":{"status":200},"settings":{"cache_bypass":true}}]}`},
		{"request_content_type_disallowed", `{"rules":[{"phase":"request","match":{"content_type":"text/event-stream"},"settings":{"cache_bypass":true}}]}`},
		{"lowercase_method", `{"rules":[{"phase":"request","match":{"method":"post"},"settings":{"cache_bypass":true}}]}`},
		{"path_missing_leading_slash", `{"rules":[{"phase":"request","match":{"path":"v1/chat"},"settings":{"cache_bypass":true}}]}`},
		{"path_contains_query", `{"rules":[{"phase":"request","match":{"path":"/v1/chat?stream=1"},"settings":{"cache_bypass":true}}]}`},
		{"path_contains_fragment", `{"rules":[{"phase":"request","match":{"path":"/v1/chat#top"},"settings":{"cache_bypass":true}}]}`},
		{"path_prefix_contains_query", `{"rules":[{"phase":"request","match":{"path_prefix":"/v1/?a=1"},"settings":{"cache_bypass":true}}]}`},
		{"both_path_and_prefix", `{"rules":[{"phase":"request","match":{"path":"/v1/chat","path_prefix":"/v1/"},"settings":{"cache_bypass":true}}]}`},
		{"header_name_without_value", `{"rules":[{"phase":"request","match":{"header_name":"Accept"},"settings":{"cache_bypass":true}}]}`},
		{"header_value_without_name", `{"rules":[{"phase":"request","match":{"header_value":"text/event-stream"},"settings":{"cache_bypass":true}}]}`},
		{"invalid_header_name", `{"rules":[{"phase":"request","match":{"header_name":"Bad Header","header_value":"1"},"settings":{"cache_bypass":true}}]}`},
		{"empty_header_value", `{"rules":[{"phase":"request","match":{"header_name":"Accept","header_value":"   "},"settings":{"cache_bypass":true}}]}`},
		{"unknown_match_key", `{"rules":[{"phase":"request","match":{"host":"example.com"},"settings":{"cache_bypass":true}}]}`},
		{"status_below_200", `{"rules":[{"phase":"response","match":{"status":199},"settings":{"gzip_enabled":false}}]}`},
		{"status_above_599", `{"rules":[{"phase":"response","match":{"status":600},"settings":{"gzip_enabled":false}}]}`},
		{"status_string", `{"rules":[{"phase":"response","match":{"status":"200"},"settings":{"gzip_enabled":false}}]}`},
		{"content_type_without_slash", `{"rules":[{"phase":"response","match":{"content_type":"text"},"settings":{"gzip_enabled":false}}]}`},
		{"content_type_wildcard_major", `{"rules":[{"phase":"response","match":{"content_type":"*/*"},"settings":{"gzip_enabled":false}}]}`},
		{"content_type_partial_minor_wildcard", `{"rules":[{"phase":"response","match":{"content_type":"text/event*"},"settings":{"gzip_enabled":false}}]}`},
		{"content_type_with_semicolon_params", `{"rules":[{"phase":"response","match":{"content_type":"text/event-stream; charset=utf-8"},"settings":{"gzip_enabled":false}}]}`},
		{"response_rejects_response_header_timeout", `{"rules":[{"phase":"response","match":{"content_type":"text/event-stream"},"settings":{"response_header_timeout":180}}]}`},
		{"response_rejects_cache_bypass", `{"rules":[{"phase":"response","match":{"content_type":"text/event-stream"},"settings":{"cache_bypass":true}}]}`},
		{"response_rejects_upstream_identity", `{"rules":[{"phase":"response","match":{"content_type":"text/event-stream"},"settings":{"upstream_identity":true}}]}`},
		{"response_rejects_write_timeout", `{"rules":[{"phase":"response","match":{"content_type":"text/event-stream"},"settings":{"write_timeout":60}}]}`},
		{"response_rejects_max_retries", `{"rules":[{"phase":"response","match":{"status":502},"settings":{"max_retries":1}}]}`},
		{"request_rejects_node_only_threads", `{"rules":[{"phase":"request","match":{"path":"/a"},"settings":{"threads":2}}]}`},
		{"request_verify_hostname_without_cert", `{"rules":[{"phase":"request","match":{"path":"/a"},"settings":{"verify_cert":false,"verify_hostname":true}}]}`},
		{"request_total_lt_connect_timeout", `{"rules":[{"phase":"request","match":{"path":"/a"},"settings":{"connection_timeout":10,"total_connection_timeout":5}}]}`},
		{"request_response_header_timeout_out_of_range", `{"rules":[{"phase":"request","match":{"path":"/a"},"settings":{"response_header_timeout":86401}}]}`},
		{"response_body_timeout_negative", `{"rules":[{"phase":"response","match":{"status":200},"settings":{"response_body_timeout":-1}}]}`},
	}

	for _, tc := range invalidPayloads {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NormalizeSite(mustSiteInput(t, tc.payload))
			require.Error(t, err)
		})
	}
}
