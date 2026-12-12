// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const migratingValue = "migrating"

// BeginMigration freezes writes after previously started flushes have committed.
// The conditional update also prevents multiple workers from copying into the same destination.
func BeginMigration(ctx context.Context) error {
	return db.WithinTx(ctx, func(ctx context.Context) error {
		conn := db.DB(ctx)
		marker := model.SystemConfig{Key: logMigrationKey}
		if err := conn.Clauses(clause.OnConflict{DoNothing: true}).Create(&marker).Error; err != nil {
			return err
		}
		result := conn.Model(&model.SystemConfig{}).
			Where("key = ? AND value = ?", logMigrationKey, "").Update("value", migratingValue)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrMigrating
		}
		// The same write fence excludes a new external reservation while
		// checking the durable markers left by interrupted ClickHouse writes.
		var pending bool
		if err := conn.Raw("SELECT EXISTS(SELECT 1 FROM w_access_delivery_receipts WHERE pending_ids IS NOT NULL)").Scan(&pending).Error; err != nil {
			return err
		}
		if pending {
			return ErrRequestCommitUnknown
		}
		return nil
	})
}

// FinishMigration switches the active database and lifts the write freeze atomically.
// An empty target releases the freeze without changing the active database.
func FinishMigration(ctx context.Context, target string) error {
	return db.WithinTx(ctx, func(ctx context.Context) error {
		conn := db.DB(ctx)
		result := conn.Model(&model.SystemConfig{}).
			Where("key = ? AND value = ?", logMigrationKey, migratingValue).Update("value", "")
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("log database migration marker is missing")
		}
		if target == "" {
			return nil
		}
		result = conn.Model(&model.SystemConfig{}).Where("key = ?", logDatabaseKey).Update("value", target)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("active log database configuration is missing")
		}
		return nil
	})
}

// WriteActive resolves the destination while holding the same lock used to freeze writes.
// The transaction spans the batch insert so a successful freeze fences every API process.
func WriteActive(ctx context.Context, write func(context.Context, *Store) error) error {
	return db.WithinTx(ctx, func(ctx context.Context) error {
		conn := db.DB(ctx)
		if conn.Name() == dbNameSQLite {
			// SQLite has no row locks. Acquire its write lock before taking the read snapshot.
			if err := conn.Model(&model.SystemConfig{}).Where("key = ?", logMigrationKey).
				UpdateColumn("value", gorm.Expr("value")).Error; err != nil {
				return err
			}
		}
		var marker model.SystemConfig
		if err := conn.Clauses(clause.Locking{Strength: "SHARE"}).Take(&marker, "key = ?", logMigrationKey).Error; err != nil {
			return err
		}
		if marker.Value == migratingValue {
			return ErrMigrating
		}
		var current model.SystemConfig
		if err := conn.Take(&current, "key = ?", logDatabaseKey).Error; err != nil {
			return err
		}
		sink, err := buildStore(ctx, current.Value, true)
		if err != nil {
			return err
		}
		return write(ctx, sink)
	})
}
