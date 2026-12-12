// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package waf defines shared error messages for WAF management.
package waf

import "errors"

const (
	errGlobalRuleSites    = "global WAF rules apply to every site"
	errInvalidRuleSiteIDs = "select at least one valid site ID"
)

// ErrIPGroupReferenced reports that an IP group cannot be deleted while referenced by WAF rules.
var ErrIPGroupReferenced = errIPGroupReferenced

var errIPGroupReferenced = errors.New("IP group is referenced by WAF rules; remove the references first")

// ErrIPGroupSyncConflict means that the group changed during synchronization.
var ErrIPGroupSyncConflict = errors.New("ipGroupSyncConflict")
