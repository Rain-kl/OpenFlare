// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// ListWAFWhitelist returns global whitelist entries in creation order.
func ListWAFWhitelist(ctx context.Context) ([]model.OpenFlareWAFWhitelistEntry, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	entries := make([]model.OpenFlareWAFWhitelistEntry, 0)
	err := conn.Order("id ASC").Find(&entries).Error
	return entries, err
}

// SaveWAFWhitelistEntry creates an entry or updates one at entry.ID.
func SaveWAFWhitelistEntry(ctx context.Context, entry *model.OpenFlareWAFWhitelistEntry) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	if entry.ID == 0 {
		return conn.Create(entry).Error
	}
	result := conn.Model(entry).Select("Domain", "PathMatch", "Path").Updates(entry)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// DeleteWAFWhitelistEntry removes an entry from the global whitelist.
func DeleteWAFWhitelistEntry(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	result := conn.Delete(&model.OpenFlareWAFWhitelistEntry{}, id)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
