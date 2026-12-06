// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store persists Automation OAuth sessions.
package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

func automationDB(ctx context.Context) *gorm.DB {
	return db.DB(db.WithPrimaryReads(ctx))
}

// CreateAutomationSession stores a hashed credential and its state.
func CreateAutomationSession(ctx context.Context, session AutomationSession) error {
	return automationDB(ctx).Create(&session).Error
}

// GetAutomationSession loads a credential that has not expired.
func GetAutomationSession(ctx context.Context, kind, signature string, now time.Time) (AutomationSession, error) {
	var session AutomationSession
	err := automationDB(ctx).First(&session, "kind = ? AND signature = ? AND expires_at > ?", kind, signature, now).Error
	return session, err
}

// ConsumeAutomationSession atomically marks an active credential as used.
func ConsumeAutomationSession(ctx context.Context, kind, signature string, now time.Time) error {
	result := automationDB(ctx).Model(&AutomationSession{}).
		Where("kind = ? AND signature = ? AND active = ? AND expires_at > ?", kind, signature, true, now).
		Update("active", false)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// DeleteAutomationSession removes one credential.
func DeleteAutomationSession(ctx context.Context, kind, signature string) error {
	return automationDB(ctx).Where("kind = ? AND signature = ?", kind, signature).Delete(&AutomationSession{}).Error
}

// RevokeAutomationSessions removes all credentials of the given kind for a grant.
func RevokeAutomationSessions(ctx context.Context, requestID, kind string) error {
	return automationDB(ctx).Where("request_id = ? AND kind = ?", requestID, kind).
		Delete(&AutomationSession{}).Error
}

// PruneAutomationSessions removes expired credential records.
func PruneAutomationSessions(ctx context.Context, now time.Time) error {
	return automationDB(ctx).Where("expires_at <= ?", now).Delete(&AutomationSession{}).Error
}

// RevokeUserAutomationGrants removes all OAuth sessions owned by the user.
func RevokeUserAutomationGrants(ctx context.Context, userID uint64) error {
	return automationDB(ctx).Where("user_id = ?", userID).Delete(&AutomationSession{}).Error
}
