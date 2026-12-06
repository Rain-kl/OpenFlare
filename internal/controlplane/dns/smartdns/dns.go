// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package smartdns owns SmartDNS routing policies and their evaluation.
package smartdns

import "strings"

const (
	// DefaultTTL is the default TTL for policy answers, in seconds.
	DefaultTTL = 60
	// MinTTL is the lowest configurable policy TTL, in seconds.
	MinTTL = 10
	// MaxTTL is the highest configurable policy TTL, in seconds.
	MaxTTL = 86400
	// DefaultCapacityWeight is the default relative weight of a DNS candidate node.
	DefaultCapacityWeight = 100

	qtypeA    = "A"
	qtypeAAAA = "AAAA"
)

// NormalizeDomain normalizes a hostname or DNS policy pattern.
func NormalizeDomain(raw string) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "."), ".")
}

// NormalizeDomainList normalizes and deduplicates DNS hostnames.
func NormalizeDomainList(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		d := NormalizeDomain(item)
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}
