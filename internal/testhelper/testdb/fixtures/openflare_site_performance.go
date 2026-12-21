// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package fixtures

// OpenFlareSitePerformancePolicy stores a site-level performance policy.
type OpenFlareSitePerformancePolicy struct {
	ID           uint   `json:"id" gorm:"primaryKey;autoIncrement"`
	Name         string `json:"name" gorm:"size:100;not null"`
	SettingsJSON string `json:"settings_json" gorm:"type:text;not null"`
}

// TableName returns the site performance policy table name.
func (OpenFlareSitePerformancePolicy) TableName() string { return "of_site_performance_policies" }
