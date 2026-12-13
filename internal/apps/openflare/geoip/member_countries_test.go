// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package geoip

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMemberCountriesLocalPrefixCoverage(t *testing.T) {
	t.Cleanup(SetServerMMDBPathForTest(filepath.Join(t.TempDir(), "Country.mmdb")))
	// No address leaves this process; public DNS addresses exercise shipped MMDB records.
	members := []string{"8.8.8.8", "8.8.8.8/32", "::ffff:8.8.8.8/128", "2001:4860:4860::8888", "2001:4860:4860::8888/128", "0.0.0.0/0", "::/0", "10.0.0.1", "not an address"}
	countries, err := MemberCountries(t.Context(), members)
	require.NoError(t, err)
	require.NotEmpty(t, countries[members[0]])
	require.Equal(t, countries[members[0]], countries[members[1]])
	require.Equal(t, countries[members[0]], countries[members[2]])
	require.NotEmpty(t, countries[members[3]])
	require.Equal(t, countries[members[3]], countries[members[4]])
	for _, member := range members[5:] {
		require.NotContains(t, countries, member)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = MemberCountries(ctx, members)
	require.ErrorIs(t, err, context.Canceled)
}
