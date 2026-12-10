// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package upgrade manages sequential post-migration platform version upgrades and user/admin notices.
package upgrade

import (
	"strings"

	"golang.org/x/mod/semver"
)

// NormalizeSemver canonicalizes a version string for SemVer comparison.
// It returns false for empty, "dev", or non-SemVer strings.
func NormalizeSemver(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "dev") {
		return "", false
	}
	if !strings.HasPrefix(trimmed, "v") {
		trimmed = "v" + trimmed
	}
	if !semver.IsValid(trimmed) {
		return "", false
	}
	return semver.Canonical(trimmed), true
}

// DisplayVersion formats a version string consistently without changing "dev".
func DisplayVersion(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "dev") {
		return trimmed
	}
	return strings.TrimPrefix(trimmed, "v")
}

// CompareVersions orders version strings by SemVer when both are valid, falling back to lexical order.
func CompareVersions(a, b string) int {
	normA, okA := NormalizeSemver(a)
	normB, okB := NormalizeSemver(b)
	if okA && okB {
		if cmp := semver.Compare(normA, normB); cmp != 0 {
			return cmp
		}
		return strings.Compare(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	if okA != okB {
		if okA {
			return -1
		}
		return 1
	}
	return strings.Compare(strings.TrimSpace(a), strings.TrimSpace(b))
}

func withinBuildCeiling(rowVersion, buildVersion string) bool {
	trimmedBuild := strings.TrimSpace(buildVersion)
	if trimmedBuild == "" || strings.EqualFold(trimmedBuild, "dev") {
		return true
	}
	buildSemver, ok := NormalizeSemver(trimmedBuild)
	if !ok {
		return true
	}
	// Prerelease/canary builds carry upcoming migrations before the final tag is cut.
	if semver.Prerelease(buildSemver) != "" {
		return true
	}
	rowSemver, rowOK := NormalizeSemver(rowVersion)
	if !rowOK {
		return true
	}
	return semver.Compare(rowSemver, buildSemver) <= 0
}
