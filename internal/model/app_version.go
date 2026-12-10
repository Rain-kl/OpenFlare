// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package model

import "time"

// AppVersion tracks platform release upgrade execution and admin modal confirmation state.
type AppVersion struct {
	ID          uint64     `json:"id" gorm:"primaryKey;autoIncrement"`
	Version     string     `json:"version" gorm:"size:64;uniqueIndex;not null"`
	Title       string     `json:"title" gorm:"size:200;not null;default:''"`
	Summary     string     `json:"summary" gorm:"type:text;not null;default:''"`
	IsApplied   bool       `json:"is_applied" gorm:"not null;default:false;index:idx_w_app_versions_is_applied"`
	AppliedAt   *time.Time `json:"applied_at"`
	ApplyError  string     `json:"apply_error" gorm:"type:text;not null;default:''"`
	IsConfirmed bool       `json:"is_confirmed" gorm:"not null;default:false;index:idx_w_app_versions_is_confirmed"`
	ConfirmedBy uint64     `json:"confirmed_by" gorm:"not null;default:0"`
	ConfirmedAt *time.Time `json:"confirmed_at"`
	CreatedAt   time.Time  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt   time.Time  `json:"updated_at" gorm:"autoUpdateTime"`
}

// TableName returns the database table name for AppVersion.
func (AppVersion) TableName() string {
	return "w_app_versions"
}
