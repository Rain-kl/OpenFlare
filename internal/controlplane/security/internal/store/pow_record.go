// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

// PoWPolicy stores the independent PoW policy for one site.
type PoWPolicy struct {
	RouteID uint   `json:"route_id"`
	Enabled bool   `json:"enabled"`
	Config  string `json:"config"`
}

type powPolicyRow struct {
	RouteID uint   `gorm:"primaryKey;autoIncrement:false"`
	Enabled bool   `gorm:"not null;default:false"`
	Config  string `gorm:"type:text;not null;default:'{}'"`
}

func (powPolicyRow) TableName() string { return "of_pow_policies" }
