// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package edgeconfig

import (
	"strings"

	"github.com/Rain-kl/OpenFlare/components/shared/edgeassets"
)

// WAFBlockPageSupportPath identifies the published WAF block HTML asset.
const WAFBlockPageSupportPath = "error_pages/waf_block.html.tmpl"

// DefaultWAFBlockPageHTML is the built-in minimalist white WAF block page.
// Placeholders {{status}}, {{host}}, {{request_id}}, {{client_ip}}, and {{reason}}
// are substituted (with HTML escaping) by the edge runtime.
var DefaultWAFBlockPageHTML = withBrandMark(edgeassets.WAFBlockPage)

// EffectiveWAFBlockPageHTML returns custom HTML when set, otherwise the built-in default.
func EffectiveWAFBlockPageHTML(cfg ConfigSnapshot) string {
	if strings.TrimSpace(cfg.WAFBlockPageHTML) == "" {
		return DefaultWAFBlockPageHTML
	}
	return cfg.WAFBlockPageHTML
}
