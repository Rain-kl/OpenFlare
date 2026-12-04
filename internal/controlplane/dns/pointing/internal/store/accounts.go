// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package store owns persisted DNS pointing connections and members.
package store

import (
	"context"

	"gorm.io/gorm"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// RemoveUnusedAccountConnection removes the connection only if no managed record uses the account.
func RemoveUnusedAccountConnection(ctx context.Context, accountID uint) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	var count int64
	if err := conn.Session(&gorm.Session{}).Model(&model.CFPointingMember{}).
		Where("dns_account_id = ?", accountID).Limit(1).Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return false, nil
	}
	err := conn.Where("dns_account_id = ?", accountID).Delete(&model.CFConnection{}).Error
	return err == nil, err
}
