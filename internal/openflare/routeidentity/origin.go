// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package routeidentity

import (
	"errors"
	"net"
	"strings"
	"unicode"
)

const maxOriginHostnameLength = 253

// Origin address validation errors shared across control-plane packages.
var (
	ErrOriginAddressRequired = errors.New("origin address must not be empty")
	ErrOriginAddressInvalid  = errors.New("invalid origin address format")
)

// NormalizeOriginAddress canonicalizes an origin IP or hostname to trimmed lowercase.
func NormalizeOriginAddress(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// ValidateOriginAddress validates a normalized origin IPv4/IPv6 literal or DNS hostname.
func ValidateOriginAddress(address string) error {
	if address == "" {
		return ErrOriginAddressRequired
	}
	if strings.Contains(address, "://") || strings.ContainsAny(address, "/?#") {
		return ErrOriginAddressInvalid
	}
	if strings.HasPrefix(address, "[") || strings.HasSuffix(address, "]") {
		return ErrOriginAddressInvalid
	}
	if ip := net.ParseIP(address); ip != nil {
		return nil
	}
	if len(address) > maxOriginHostnameLength {
		return ErrOriginAddressInvalid
	}
	for label := range strings.SplitSeq(address, ".") {
		if !validOriginHostLabel(label) {
			return ErrOriginAddressInvalid
		}
	}
	return nil
}

func validOriginHostLabel(label string) bool {
	if len(label) == 0 || len(label) > maxLabelLength {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for _, r := range label {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' {
			return false
		}
	}
	return true
}

// JoinOriginHostPort formats an origin IPv4/IPv6/hostname and port into host:port form.
func JoinOriginHostPort(address, port string) string {
	return net.JoinHostPort(address, port)
}
