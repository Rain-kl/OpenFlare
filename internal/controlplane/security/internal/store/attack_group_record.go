// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import "time"

// AttackGroup stores category levels and individual rule overrides.
type AttackGroup struct {
	ID            uint              `json:"id"`
	Name          string            `json:"name"`
	Levels        map[string]string `json:"levels"`
	RuleOverrides map[string]string `json:"rule_overrides,omitempty"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

type attackGroupRow struct {
	ID            uint `gorm:"primaryKey"`
	Name          string
	Levels        map[string]string `gorm:"serializer:json;type:text"`
	RuleOverrides map[string]string `gorm:"serializer:json;type:text"`
	UpdatedAt     time.Time
}

func (attackGroupRow) TableName() string { return "of_attack_groups" }
