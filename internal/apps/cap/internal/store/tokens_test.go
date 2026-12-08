// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTokensAtomicConsumption(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, database *gorm.DB) {
		ctx := context.Background()
		s := Tokens{}
		require.NoError(t, s.Set(ctx, "challenge", "fixture", time.Minute))
		require.Error(t, s.Set(ctx, "challenge", "replacement", time.Minute))
		var winners atomic.Int32
		var wg sync.WaitGroup
		for range 32 {
			wg.Go(func() {
				value, ok, err := (Tokens{}).GetAndDelete(ctx, "challenge")
				if err != nil {
					t.Error(err)
				}
				if ok {
					if value != "fixture" {
						t.Error("unexpected consumed value")
					}
					winners.Add(1)
				}
			})
		}
		wg.Wait()
		require.EqualValues(t, 1, winners.Load())
		require.NoError(t, database.Exec("INSERT INTO w_cap_tokens VALUES (?, ?, ?)", "expired", "fixture", time.Now().Add(-time.Second).UnixNano()).Error)
		_, ok, err := s.GetAndDelete(ctx, "expired")
		require.NoError(t, err)
		require.False(t, ok)
		require.Error(t, db.WithinTx(ctx, func(txCtx context.Context) error {
			return s.Set(txCtx, "nested", "fixture", time.Minute)
		}))
	})
}

func TestTokensFailClosedWithoutDatabase(t *testing.T) {
	// The package test database is closed/reset by the migrated DB helpers.
	testdb.OpenMigratedSQLite(t)
	db.SetDB(nil)
	s := Tokens{}
	ctx := context.Background()
	require.Error(t, s.Set(ctx, "challenge", "fixture", time.Minute))
	value, ok, err := s.GetAndDelete(ctx, "challenge")
	require.Error(t, err)
	require.False(t, ok)
	require.Empty(t, value)
}

func TestTokensBoundedCleanup(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, database *gorm.DB) {
		ctx := context.Background()
		s := Tokens{}
		require.NoError(t, s.Set(ctx, "live", "fixture", time.Minute))
		expired := time.Now().Add(-time.Hour).UnixNano()
		require.NoError(t, database.Transaction(func(tx *gorm.DB) error {
			for i := range cleanupBatch + 5 {
				if err := tx.Exec("INSERT INTO w_cap_tokens VALUES (?, ?, ?)", fmt.Sprintf("expired-%d", i), "fixture", expired).Error; err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, s.Set(ctx, "new", "fixture", time.Minute))
		var count int64
		require.NoError(t, database.Table("w_cap_tokens").Where("expires_at = ?", expired).Count(&count).Error)
		require.EqualValues(t, 5, count)
		value, ok, err := s.GetAndDelete(ctx, "live")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "fixture", value)
		require.NoError(t, s.Set(ctx, "next", "fixture", time.Minute))
		require.NoError(t, database.Table("w_cap_tokens").Where("expires_at = ?", expired).Count(&count).Error)
		require.Zero(t, count)
	})
}
