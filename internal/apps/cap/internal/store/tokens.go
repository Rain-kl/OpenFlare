// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store provides durable single-use Cap token storage.
package store

import (
	"context"
	"errors"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

const cleanupBatch = 256

// Tokens owns the single-use state of Cap. Redis is not authoritative for
// these records: restoring an older broker image must not resurrect a proof.
type Tokens struct{}

func connection(ctx context.Context) (*gorm.DB, error) {
	// Consumption must commit before a protected action is allowed. Reusing an
	// outer transaction could resurrect a consumed proof if that action fails.
	if db.InTx(ctx) {
		return nil, errors.New("cap token operation requires an independent transaction")
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	return conn, nil
}

// Set records a non-expired single-use token in the authoritative SQL store.
func (Tokens) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	conn, err := connection(ctx)
	if err != nil {
		return err
	}
	if ttl <= 0 {
		return errors.New("cap token TTL must be positive")
	}
	now := time.Now()
	// Bound cleanup work per issuance and reuse the expiry index. This is
	// opportunistic cleanup, not a periodic background job.
	return conn.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM w_cap_tokens WHERE token_key IN (SELECT token_key FROM w_cap_tokens WHERE expires_at <= ? ORDER BY expires_at LIMIT ?) AND expires_at <= ?", now.UnixNano(), cleanupBatch, now.UnixNano()).Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO w_cap_tokens (token_key, token_value, expires_at) VALUES (?, ?, ?)", key, value, now.Add(ttl).UnixNano()).Error
	})
}

// GetAndDelete atomically consumes a token, committing before returning success.
func (Tokens) GetAndDelete(ctx context.Context, key string) (string, bool, error) {
	conn, err := connection(ctx)
	if err != nil {
		return "", false, err
	}
	var row struct {
		TokenValue string
	}
	// Both supported databases implement DELETE RETURNING. Use primary reads
	// explicitly so GORM cannot route this statement through a read replica.
	consumed := false
	err = conn.Transaction(func(tx *gorm.DB) error {
		result := tx.Raw("DELETE FROM w_cap_tokens WHERE token_key = ? AND expires_at > ? RETURNING token_value", key, time.Now().UnixNano()).Scan(&row)
		if result.Error != nil {
			return result.Error
		}
		consumed = result.RowsAffected == 1
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return row.TokenValue, consumed, nil
}
