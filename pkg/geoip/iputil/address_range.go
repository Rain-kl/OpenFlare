// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package iputil

import (
	"errors"
	"net/netip"
)

// MappedIPv4PrefixBits is the IPv6 prefix occupied by the IPv4 mapping.
const MappedIPv4PrefixBits = 96

// ParseAddressRange accepts a single host or CIDR for a request-log filter.
// Mapped literals denote IPv4. A shorter-than-/96 mask on a mapped input
// is ambiguous, unlike a native IPv6 input whose numeric range spans it.
func ParseAddressRange(raw string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(raw)
	if err != nil {
		a, err := netip.ParseAddr(raw)
		if err != nil || a.Zone() != "" {
			return netip.Prefix{}, errors.New("invalid IP address or CIDR")
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	return NormalizeAddressRange(p)
}

// NormalizeAddressRange also checks typed Go callers which bypass text parsing.
func NormalizeAddressRange(p netip.Prefix) (netip.Prefix, error) {
	if !p.IsValid() {
		return netip.Prefix{}, errors.New("invalid address prefix")
	}
	if p.Addr().Is4In6() {
		if p.Bits() < MappedIPv4PrefixBits {
			return netip.Prefix{}, errors.New("mapped IPv4 prefixes need a mask of at least 96 bits")
		}
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-MappedIPv4PrefixBits)
	}
	return p.Masked(), nil
}

// AddressKey encodes a family marker and network-order bytes suitable for
// SQLite range comparisons. A mapped endpoint can belong to a native IPv6
// prefix, so callers normalize host observations only, never range endpoints.
func AddressKey(a netip.Addr) []byte {
	family := byte('6')
	if a.Is4() {
		family = '4'
	}
	return append([]byte{family}, a.AsSlice()...)
}
