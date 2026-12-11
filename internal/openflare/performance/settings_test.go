// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package performance

import (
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
