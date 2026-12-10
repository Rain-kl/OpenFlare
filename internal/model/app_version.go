// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package model

import "time"

const (
	// AppVersionNoticeUpgrade notifies admins after a version upgrade completes.
	AppVersionNoticeUpgrade = "upgrade"
	// AppVersionNoticeConsent prompts users or admins to accept a policy or usage notice.
	AppVersionNoticeConsent = "consent"
	// AppVersionNoticeSilent applies the version upgrade without displaying a frontend popup.
	AppVersionNoticeSilent = "silent"

	// AppVersionScopeAdmin targets platform administrators (globally acknowledged once).
	AppVersionScopeAdmin = "admin"
	// AppVersionScopeAllUsers targets every signed-in user (acknowledged per user).
	AppVersionScopeAllUsers = "all_users"
)

// AppVersion tracks platform release application status and global notice confirmation state.
type AppVersion struct {
	ID             uint64     `json:"id" gorm:"primaryKey;autoIncrement"`
	Version        string     `json:"version" gorm:"size:64;uniqueIndex;not null"`
	Title          string     `json:"title" gorm:"size:200;not null;default:''"`
	Summary        string     `json:"summary" gorm:"type:text;not null;default:''"`
	NoticeKind     string     `json:"notice_kind" gorm:"size:32;not null;default:'upgrade'"`
	NoticeScope    string     `json:"notice_scope" gorm:"size:32;not null;default:'admin';index:idx_w_app_versions_notice_scope"`
	RequireConsent bool       `json:"require_consent" gorm:"not null;default:false"`
	IsApplied      bool       `json:"is_applied" gorm:"not null;default:false;index:idx_w_app_versions_is_applied"`
	AppliedAt      *time.Time `json:"applied_at"`
	ApplyError     string     `json:"apply_error" gorm:"type:text;not null;default:''"`
	IsConfirmed    bool       `json:"is_confirmed" gorm:"not null;default:false;index:idx_w_app_versions_is_confirmed"`
	ConfirmedBy    uint64     `json:"confirmed_by" gorm:"not null;default:0"`
	ConfirmedAt    *time.Time `json:"confirmed_at"`
	CreatedAt      time.Time  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt      time.Time  `json:"updated_at" gorm:"autoUpdateTime"`
}

// TableName returns the database table name for AppVersion.
func (AppVersion) TableName() string {
	return "w_app_versions"
}

// AppVersionAck records per-user acknowledgements for version notices and consent agreements.
type AppVersionAck struct {
	ID          uint64    `json:"id" gorm:"primaryKey;autoIncrement"`
	Version     string    `json:"version" gorm:"size:64;uniqueIndex:uidx_w_app_version_acks_version_user;not null"`
	UserID      uint64    `json:"user_id" gorm:"uniqueIndex:uidx_w_app_version_acks_version_user;index:idx_w_app_version_acks_user_id;not null"`
	Accepted    bool      `json:"accepted" gorm:"not null;default:true"`
	ConfirmedAt time.Time `json:"confirmed_at" gorm:"not null"`
	CreatedAt   time.Time `json:"created_at" gorm:"autoCreateTime"`
}

// TableName returns the database table name for AppVersionAck.
func (AppVersionAck) TableName() string {
	return "w_app_version_acks"
}
