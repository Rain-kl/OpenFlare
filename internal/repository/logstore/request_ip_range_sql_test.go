// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"github.com/stretchr/testify/require"
	"net/netip"
	"regexp"
	"strings"
	"testing"
)

func TestRequestIPRangeSQLBindsAllUserValues(t *testing.T) {
	for _, engine := range []string{dbNameSQLite, dbNamePostgres, dbNameClickHouse} {
		for _, prefix := range []string{"198.51.100.124/32", "198.51.100.124/29", "2001:db8:592::1/61", "::ffff:198.51.100.124/125"} {
			sql, bound := requestIPRangePredicate(engine, netip.MustParsePrefix(prefix))
			require.NotEmpty(t, bound)
			require.Equal(t, len(bound), strings.Count(sql, "?"))
			require.NotContains(t, sql, "198.51.100")
			require.NotContains(t, sql, "db8:592")
		}
		for _, p := range []netip.Prefix{{}, netip.MustParsePrefix("::ffff:192.0.2.1/80")} {
			sql, args := requestIPRangePredicate(engine, p)
			require.Equal(t, "1 = 0", sql)
			require.Empty(t, args)
		}
	}
}

// Cross-check the shared literal grammar against netip at every compression
// position, with valid and malformed embedded IPv4 tails. Real driver tests
// separately exercise the regex engines, parameter binding and native casts.
func TestRequestIPRangeHostGrammar(t *testing.T) {
	re := regexp.MustCompile(requestHostRE)
	check := func(s string) {
		t.Helper()
		a, err := netip.ParseAddr(s)
		require.Equal(t, err == nil && a.Zone() == "", re.MatchString(s), s)
	}
	parts := []string{"a", "0", "F", "0010", "ffff", "0", "3", "b", "00a", "7"}
	tails := []string{"", "192.0.2.1", "192.0.02.1", "192.0.2.256", "::", "abcd1", "[::1]"}
	for left := 0; left <= len(parts); left++ {
		l := strings.Join(parts[:left], ":")
		check(l)
		for right := 0; right <= len(parts); right++ {
			for _, tail := range tails {
				r := strings.Join(parts[:right], ":")
				if tail != "" {
					if r != "" {
						r += ":"
					}
					r += tail
				}
				check(l + "::" + r)
				check(l + ":" + r)
			}
		}
	}
}
