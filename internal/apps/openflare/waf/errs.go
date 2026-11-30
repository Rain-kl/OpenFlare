// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package waf defines shared error messages for WAF management.
package waf

import "errors"

const (
	errGlobalRuleSites    = "global WAF rules apply to every site"
	errInvalidRuleSiteIDs = "select at least one valid site ID"
)

var errIPGroupReferenced = errors.New("IP group is referenced by WAF rules; remove the references first")
