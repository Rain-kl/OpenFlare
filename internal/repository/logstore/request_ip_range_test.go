// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"net/netip"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/pkg/geoip/iputil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIPProfileRanges(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		s, err := logstore.BuildForMigration(t.Context(), dialect)
		require.NoError(t, err)
		exerciseRequestRange(t, s.AccessLogs)
	})
}

func exerciseRequestRange(t *testing.T, st logstore.AccessLogStore) {
	t.Helper()
	at := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, st.EnsurePartitions(t.Context(), at.Add(-time.Hour), at.Add(time.Hour)))
	texts := []string{"0.0.0.0", "192.0.2.0", "192.0.2.1", "192.0.2.255", "192.0.3.0", "255.255.255.255", "::", "::1", "::fffe:0:0", "::fffe:ffff:ffff", "::ffff:0:0", "::ffff:c000:201", "::FFFF:192.0.2.255", "::ffff:ffff:ffff", "::1:0:0:0", "::c000:201", "2001:0DB8:0000::1", "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff", "", "invalid", "127.1", "9", "010.0.0.1", "::1/128", "fe80::1%eth0", "10.0.0.1:123", "192.0. 2.1", "192.0.2.1/32",
		// Dotted tails consume exactly two hextets, with no padded decimal octets.
		"0000:0:0000:0:0:FfFf:c000:0201", "0.0.0.0:80", "::ffff:192.0.02.1", "::192.000.2.1", "::ffff:0.0.0.001", "::ffff:256.0.0.1", "::0.00.0.0",
		"::192.0.2.1", "0:0:0:0:0:ffff:192.0.2.1", "2001:db8:1:2:3:4:192.0.2.1",
		"1:2:3:4:5::192.0.2.1", "1:2:3:4:5:6::192.0.2.1", "::1:2:3:4:5:192.0.2.1",
		"1:2:3:4:5:6:7:8", "1::2:3:4:5:6:7", "1:2::3:4:5:6:7", "1:2:3::4:5:6:7",
		"1:2:3:4::5:6:7", "1:2:3:4:5::6:7", "1:2:3:4:5:6::7", "1:2:3:4:5:6:7::",
		"1:2:3:4:5:6:7", "1:2:3:4:5:6:7:8:9", "::0::0", "2001:g::", "fffff::",
		"00000::1", "1:2:3:4:5:6:192.0.2.1", "::ffff:ffff:fffe", "::ffff:0:192.0.2.1",
		"0:0:0:0:FFFF:FFFF:FFFF:FFFF", "01:0:0:0:0:0:0:1", "::ffff:0:0%0",
	}
	for _, node := range []string{"allowed", "another"} {
		var rows []analytics.NodeAccessLog
		for i, s := range texts {
			rows = append(rows, analytics.NodeAccessLog{ID: uint64(i + 1), NodeID: node, RemoteAddr: s, LoggedAt: at, StatusCode: 200, BytesSent: 1})
			if node == "another" {
				rows[i].ID += uint64(len(texts))
			}
		}
		require.NoError(t, st.BatchInsertNodeAccessLogs(t.Context(), rows))
	}
	for _, raw := range []string{"0.0.0.0/0", "192.0.2.0/24", "192.0.2.1", "192.0.2.255/32", "::ffff:c000:201/120", "::ffff:0:0/96", "::ffff:192.0.2.1", "::/0", "::/80", "::fffe:0:0/95", "::fffe:ffff:ffff/127", "::1:0:0:0/96", "::/79", "::/96", "::/127", "::1", "::c000:201", "2001:db8::1", "ffff::/16"} {
		t.Run(raw, func(t *testing.T) {
			p, err := iputil.ParseAddressRange(raw)
			require.NoError(t, err)
			q := model.OpenFlareAccessLogQuery{NodeID: "allowed", RemoteAddrRange: &p}
			got, err := st.List(t.Context(), q)
			require.NoError(t, err)
			var want, actual []string
			for _, s := range texts {
				a, err := netip.ParseAddr(s)
				if err == nil && a.Zone() == "" && p.Contains(a.Unmap()) {
					want = append(want, s)
				}
			}
			for _, r := range got {
				require.Equal(t, "allowed", r.NodeID)
				actual = append(actual, r.RemoteAddr)
			}
			require.ElementsMatch(t, want, actual)
			count, _, _, err := st.Count(t.Context(), q)
			require.NoError(t, err)
			require.EqualValues(t, len(want), count)
			q.Since, q.Until, q.PageSize = at.Add(-time.Second), at.Add(time.Second), 200
			profiles, err := st.IPSummaries(t.Context(), q, at)
			require.NoError(t, err)
			var observed []string
			for _, r := range profiles {
				observed = append(observed, r.RemoteAddr)
				require.EqualValues(t, 1, r.TotalRequests)
			}
			require.ElementsMatch(t, want, observed)
			n, err := st.CountIPSummaries(t.Context(), q)
			require.NoError(t, err)
			require.EqualValues(t, len(want), n)

		})
	}
	q := model.OpenFlareAccessLogQuery{NodeID: "allowed", RemoteAddr: "192.0.2"}
	got, err := st.List(t.Context(), q)
	require.NoError(t, err)
	require.Len(t, got, 4)
	total, _, _, err := st.Count(t.Context(), q)
	require.NoError(t, err)
	require.EqualValues(t, 4, total)
	q.RemoteAddr = "::ffff:c000:201"
	q.ExactRemoteAddr = true
	got, err = st.List(t.Context(), q)
	require.NoError(t, err)
	require.Len(t, got, 1)
	total, _, _, err = st.Count(t.Context(), q)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	invalid := netip.Prefix{}
	q.RemoteAddrRange = &invalid
	got, err = st.List(t.Context(), q)
	require.NoError(t, err)
	require.Empty(t, got)
}
