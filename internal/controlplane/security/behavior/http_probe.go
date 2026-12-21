// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	_ "embed"
	"path"
	"strings"
)

// CrowdSec Hub 28f057746e54e7f489ee25395de81e37513d739f,
// scenarios/crowdsecurity/http-probing.yaml, verbatim. See hub/LICENSE.
//
//go:embed hub/http-probing.yaml
var httpScenario string

//go:embed probing_scenarios.yaml
var probingScenarios string

const (
	// HTTPProbe is the pinned Hub scenario for multi-path HTTP probing.
	HTTPProbe = "crowdsecurity/http-probing"
	// UnroutedProbing identifies repeated probing against unrouted hosts.
	UnroutedProbing = "openflare/unrouted-probing"
	// ClientErrorBurst identifies repeated HTTP 401 client errors on a single target.
	ClientErrorBurst = "openflare/client-error-burst"
	probeVersion     = "0.5"
)

// StaticResource matches non-executable static asset extensions using the
// pinned CrowdSec HTTP parser set so probing and burst detectors stay aligned.
func StaticResource(p string) bool {
	switch strings.ToUpper(path.Ext(p)) {
	case ".JPG", ".CSS", ".JS", ".JPEG", ".PNG", ".SVG", ".MAP", ".ICO", ".OTF", ".GIF", ".MP3", ".MP4", ".WOFF", ".WOFF2", ".TTF", ".EOT", ".WEBP", ".WAV", ".GZ", ".BROTLI", ".BVR", ".TS", ".BMP", ".AVIF", ".MJS", ".TGZ":
		return true
	}
	return false
}
