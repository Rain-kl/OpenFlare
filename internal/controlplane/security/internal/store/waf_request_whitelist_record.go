// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

// WAFWhitelistEntry exempts requests matching both its domain and path.
type WAFWhitelistEntry struct {
	ID        uint   `json:"id"`
	Domain    string `json:"domain"`
	PathMatch string `json:"path_match"`
	Path      string `json:"path"`
}

type whitelistRow struct {
	ID        uint `gorm:"primaryKey"`
	Domain    string
	PathMatch string
	Path      string
}

func (whitelistRow) TableName() string { return "of_waf_request_whitelist" }
