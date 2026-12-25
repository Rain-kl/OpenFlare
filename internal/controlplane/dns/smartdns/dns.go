// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package smartdns owns SmartDNS routing policies, JDM compilation, and instance management.
package smartdns

import (
	"math"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// SelectedAnswer aliases the selected node answer returned by openflare-dns simulation.
type SelectedAnswer = protocol.DNSSelectedAnswer

// CandidateTrace aliases the per-node scoring trace returned by openflare-dns simulation.
type CandidateTrace = protocol.DNSCandidateTrace

// SelectionResult aliases the full selection outcome returned by openflare-dns simulation.
type SelectionResult = protocol.DNSSelectionResult

const (
	// DefaultTTL is the default TTL for policy answers, in seconds.
	DefaultTTL = 60
	// MinTTL is the lowest configurable policy TTL, in seconds.
	MinTTL = 10
	// MaxTTL is the highest configurable policy TTL, in seconds.
	MaxTTL = 86400
	// DefaultCapacityWeight is the default relative weight of a DNS candidate node.
	DefaultCapacityWeight = 100

	scoreRoundFactor = 10000
	qtypeA           = "A"
	qtypeAAAA        = "AAAA"
)

func round4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*scoreRoundFactor) / scoreRoundFactor
}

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
