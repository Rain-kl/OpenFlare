// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package performance

import (
	"encoding/json"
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
