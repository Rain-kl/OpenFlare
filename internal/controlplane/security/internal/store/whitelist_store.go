// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

// ListWAFWhitelist returns global whitelist entries in creation order.
func ListWAFWhitelist(ctx context.Context) ([]WAFWhitelistEntry, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	entries := make([]WAFWhitelistEntry, 0)
	err := conn.Model(&whitelistRow{}).Order("id ASC").Find(&entries).Error
	return entries, err
}

// SaveWAFWhitelistEntry creates an entry or updates one at entry.ID.
func SaveWAFWhitelistEntry(ctx context.Context, entry *WAFWhitelistEntry) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	row := (*whitelistRow)(entry)
	if row.ID == 0 {
		return conn.Create(row).Error
	}
	result := conn.Model(row).Select("Domain", "PathMatch", "Path").Updates(row)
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
	result := conn.Delete(&whitelistRow{}, id)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
