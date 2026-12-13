// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"net/netip"

	"github.com/Rain-kl/OpenFlare/pkg/geoip/iputil"
)

// p is already a validated, canonical network. Endpoints inherit its
// family: ::/80 ends in the mapped numeric block without becoming IPv4.
func rangeLast(p netip.Prefix) netip.Addr {
	const bitsPerByte = 8
	b := p.Addr().AsSlice()
	for i := p.Bits(); i < len(b)*bitsPerByte; i++ {
		b[i/bitsPerByte] |= 1 << (bitsPerByte - 1 - i%bitsPerByte)
	}
	a, _ := netip.AddrFromSlice(b)
	return a
}

// RFC 3986 §3.2.2: strict host literals, excluding zones, masks and ports.
// Both backends have more permissive conversions than netip. Share the full
// grammar so malformed historical text never reaches PostgreSQL's unsafe
// cast and ClickHouse cannot normalize a leading-zero embedded IPv4 octet.
// Each compressed IPv6 alternative below mirrors one RFC IPv6address rule.
// ASCII ranges are deliberate; do not use locale-sensitive character classes.
const (
	octet  = "(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])"
	v4Host = "(" + octet + "[.]){3}" + octet
	h16    = "[0-9A-Fa-f]{1,4}"
	hc     = "(" + h16 + ":)"
	ls32   = "(" + h16 + ":" + h16 + "|" + v4Host + ")"
	v6Host = hc + "{6}" + ls32 + "|::" + hc + "{5}" + ls32 +
		"|(" + h16 + ")?::" + hc + "{4}" + ls32 +
		"|(" + hc + "{0,1}" + h16 + ")?::" + hc + "{3}" + ls32 +
		"|(" + hc + "{0,2}" + h16 + ")?::" + hc + "{2}" + ls32 +
		"|(" + hc + "{0,3}" + h16 + ")?::" + h16 + ":" + ls32 +
		"|(" + hc + "{0,4}" + h16 + ")?::" + ls32 +
		"|(" + hc + "{0,5}" + h16 + ")?::" + h16 +
		"|(" + hc + "{0,6}" + h16 + ")?::"
	requestHostRE = "^(" + v4Host + "|" + v6Host + ")$"
)

func requestIPRangePredicate(dialect string, input netip.Prefix) (string, []any) {
	p, err := iputil.NormalizeAddressRange(input)
	if err != nil {
		return "1 = 0", nil
	}
	a := p.Addr()
	switch dialect {
	case dbNameSQLite:
		return "of_request_ip_key(remote_addr) BETWEEN ? AND ?", []any{iputil.AddressKey(a), iputil.AddressKey(rangeLast(p))}
	case dbNamePostgres:
		if a.Is4() && p.IsSingleIP() {
			// Plain IPv4 has one strict spelling. A historical IPv4-mapped
			// IPv6 spelling starts with a compressed colon or a zero hextet.
			// Keep this cheap prefilter outside the guarded cast so an index
			// can seek the few candidate prefixes instead of parsing each row.
			return `(remote_addr = ? OR ((remote_addr LIKE ':%' OR remote_addr LIKE '0%:%') AND CASE WHEN remote_addr COLLATE "C" ~ ? THEN remote_addr::inet = ?::inet ELSE false END))`, []any{a.String(), requestHostRE, netip.AddrFrom16(a.As16()).String()}
		}
		var match string
		args := []any{requestHostRE, p.String()}
		if a.Is4() {
			m := netip.PrefixFrom(netip.AddrFrom16(a.As16()), iputil.MappedIPv4PrefixBits+p.Bits())
			match = "(remote_addr::inet <<= ?::inet OR remote_addr::inet <<= ?::inet)"
			args = append(args, m.String())
		} else {
			match = "(remote_addr::inet <<= ?::inet AND NOT (remote_addr::inet <<= '::ffff:0:0/96'::inet))"
		}
		return `CASE WHEN remote_addr COLLATE "C" ~ ? THEN ` + match + " ELSE false END", args
	case dbNameClickHouse:
		// toIPv6OrNull accepts dotted IPv4 and maps it into ::ffff:0:0/96.
		// NULL never matches; split that family back out in native IPv6 queries.
		part := "toIPv6OrNull(remote_addr) BETWEEN toIPv6(?) AND toIPv6(?)"
		if a.Is6() {
			part = "(" + part + " AND toIPv6OrNull(remote_addr) NOT BETWEEN toIPv6('::ffff:0:0') AND toIPv6('::ffff:ffff:ffff'))"
		}
		return "(match(remote_addr, ?) AND " + part + ")", []any{requestHostRE, a.String(), rangeLast(p).String()}
	default:
		return "1 = 0", nil
	}
}
