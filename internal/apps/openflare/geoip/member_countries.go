// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package geoip

import (
	"context"
	"net"
	"net/netip"

	"github.com/oschwald/maxminddb-golang"
)

// MemberCountries reads the local country database once for a group. A CIDR is
// labeled only if a single MMDB record covers the entire prefix.
func MemberCountries(ctx context.Context, members []string) (map[string]string, error) {
	countries := make(map[string]string)
	if len(members) == 0 {
		return countries, nil
	}
	path, err := EnsureServerMMDB()
	if err != nil {
		return nil, err
	}
	reader, err := maxminddb.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }() // read-only MMDB handle; close error cannot affect lookup results
	for _, member := range members {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pref, err := netip.ParsePrefix(member)
		if err != nil {
			addr, err := netip.ParseAddr(member)
			if err != nil {
				continue
			}
			addr = addr.Unmap()
			pref = netip.PrefixFrom(addr, addr.BitLen())
		}
		if pref.Addr().Is4In6() {
			const ipv4MappedPrefixBits = 96
			if pref.Bits() < ipv4MappedPrefixBits {
				continue
			}
			pref = netip.PrefixFrom(pref.Addr().Unmap(), pref.Bits()-ipv4MappedPrefixBits)
		}
		pref = pref.Masked()
		var record struct {
			Country struct {
				ISO string `maxminddb:"iso_code"`
			} `maxminddb:"country"`
		}
		network, found, err := reader.LookupNetwork(net.IP(pref.Addr().AsSlice()), &record)
		if err != nil {
			return nil, err
		}
		if !found || record.Country.ISO == "" {
			continue
		}
		bits, width := network.Mask.Size()
		if width == pref.Addr().BitLen() && bits <= pref.Bits() {
			countries[member] = record.Country.ISO
		}
	}
	return countries, nil
}
