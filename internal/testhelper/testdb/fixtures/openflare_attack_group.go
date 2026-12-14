// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package fixtures

import "time"

// OpenFlareAttackGroup stores category levels, rule overrides, and block threshold.
type OpenFlareAttackGroup struct {
	ID             uint              `json:"id" gorm:"primaryKey"`
	Name           string            `json:"name"`
	Levels         map[string]string `json:"levels" gorm:"serializer:json;type:text"`
	RuleOverrides  map[string]string `json:"rule_overrides,omitempty" gorm:"serializer:json;type:text"`
	BlockThreshold uint              `json:"block_threshold" gorm:"not null;default:70"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// TableName returns the attack group configuration table.
func (OpenFlareAttackGroup) TableName() string { return "of_attack_groups" }
