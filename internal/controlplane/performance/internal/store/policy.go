// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import "time"

// defaultPolicyKey identifies the policy inherited by unassigned Pingora nodes.
const defaultPolicyKey = "default"

// Policy is a named collection of Pingora parameters.
type Policy struct {
	ID           uint
	Name         string
	PresetKey    *string
	SettingsJSON string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type policyRow struct {
	ID           uint    `gorm:"primaryKey;autoIncrement"`
	Name         string  `gorm:"size:100;not null"`
	PresetKey    *string `gorm:"size:16;unique"`
	SettingsJSON string  `gorm:"type:text;not null"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (policyRow) TableName() string {
	return "of_performance_policies"
}

// IsDefault reports whether the policy is inherited by nodes without an assignment.
func (p Policy) IsDefault() bool {
	return p.PresetKey != nil && *p.PresetKey == defaultPolicyKey
}
