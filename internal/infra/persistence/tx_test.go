// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type txTestRow struct {
	ID   uint `gorm:"primaryKey"`
	Name string
}

func openTxTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	database, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "tx_test.sqlite")), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	require.NoError(t, enableSQLiteWAL(database))
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(4)
	require.NoError(t, database.AutoMigrate(&txTestRow{}))
	prev := db
	SetDB(database)
	t.Cleanup(func() {
		SetDB(prev)
		require.NoError(t, sqlDB.Close())
	})
	return database
}

func TestWithinTxSemantics(t *testing.T) {
	t.Run("returns ErrDatabaseNotInitialized when db is nil", func(t *testing.T) {
		prev := db
		SetDB(nil)
		t.Cleanup(func() { SetDB(prev) })

		err := WithinTx(context.Background(), func(context.Context) error { return nil })
		require.ErrorIs(t, err, ErrDatabaseNotInitialized)
	})

	t.Run("commits writes and joins nested WithinTx", func(t *testing.T) {
		_ = openTxTestDB(t)
		ctx := context.Background()
		require.False(t, InTx(ctx))

		err := WithinTx(ctx, func(outerCtx context.Context) error {
			require.True(t, InTx(outerCtx))
			if err := DB(outerCtx).Create(&txTestRow{Name: "outer"}).Error; err != nil {
				return err
			}
			return WithinTx(outerCtx, func(innerCtx context.Context) error {
				require.True(t, InTx(innerCtx))
				return DB(innerCtx).Create(&txTestRow{Name: "inner"}).Error
			})
		})
		require.NoError(t, err)

		var count int64
		require.NoError(t, DB(ctx).Model(&txTestRow{}).Count(&count).Error)
		require.Equal(t, int64(2), count)
	})

	t.Run("inner error rolls back outer writes", func(t *testing.T) {
		_ = openTxTestDB(t)
		ctx := context.Background()
		boom := errors.New("boom")

		err := WithinTx(ctx, func(outerCtx context.Context) error {
			require.NoError(t, DB(outerCtx).Create(&txTestRow{Name: "outer"}).Error)
			return WithinTx(outerCtx, func(innerCtx context.Context) error {
				require.NoError(t, DB(innerCtx).Create(&txTestRow{Name: "inner"}).Error)
				return boom
			})
		})
		require.ErrorIs(t, err, boom)

		var count int64
		require.NoError(t, DB(ctx).Model(&txTestRow{}).Count(&count).Error)
		require.Zero(t, count)
	})

	t.Run("WithoutTx detaches outer transaction", func(t *testing.T) {
		_ = openTxTestDB(t)
		ctx := context.Background()
		boom := errors.New("rollback outer")

		err := WithinTx(ctx, func(outerCtx context.Context) error {
			require.NoError(t, DB(outerCtx).Create(&txTestRow{Name: "rolled-back"}).Error)

			var txCount int64
			require.NoError(t, DB(outerCtx).Model(&txTestRow{}).Count(&txCount).Error)
			require.Equal(t, int64(1), txCount)

			detached := WithoutTx(outerCtx)
			require.False(t, InTx(detached))
			var outsideCount int64
			require.NoError(t, DB(detached).Model(&txTestRow{}).Count(&outsideCount).Error)
			require.Zero(t, outsideCount)
			return boom
		})
		require.ErrorIs(t, err, boom)

		var rows []txTestRow
		require.NoError(t, DB(ctx).Find(&rows).Error)
		require.Empty(t, rows)
	})
}
