// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import "time"

// DefaultAttackGroupBlockThreshold is the default cumulative raw evidence threshold before blocking.
const DefaultAttackGroupBlockThreshold uint = 70

// AttackGroup stores category levels, rule overrides, and block threshold.
type AttackGroup struct {
	ID             uint              `json:"id"`
	Name           string            `json:"name"`
	Levels         map[string]string `json:"levels"`
	RuleOverrides  map[string]string `json:"rule_overrides,omitempty"`
	BlockThreshold uint              `json:"block_threshold"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

type attackGroupRow struct {
	ID             uint `gorm:"primaryKey"`
	Name           string
	Levels         map[string]string `gorm:"serializer:json;type:text"`
	RuleOverrides  map[string]string `gorm:"serializer:json;type:text"`
	BlockThreshold uint              `gorm:"not null;default:70"`
	UpdatedAt      time.Time
}

func (attackGroupRow) TableName() string { return "of_attack_groups" }
