// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Reservation states distinguish active, replayable and indeterminate writes.
const (
	Processing = "processing"
	Succeeded  = "succeeded"
	Unknown    = "unknown"
)

// IdempotencyRow holds one active or completed write reservation.
type IdempotencyRow struct {
	UserID      uint64
	OperationID string
	KeyHash     string
	RequestHash string
	RequestID   string
	StartedAt   time.Time
	ExpiresAt   time.Time
	State       string
	Response    string
}

// TableName identifies the automation idempotency table.
func (IdempotencyRow) TableName() string { return "w_automation_idempotency" }

func reservation(ctx context.Context, row IdempotencyRow) *gorm.DB {
	return automationDB(ctx).Where("user_id = ? AND operation_id = ? AND key_hash = ?", row.UserID, row.OperationID, row.KeyHash)
}

// Reserve inserts a new attempt or returns the existing one. The conflict condition
// replaces expired rows atomically, including in deployments without a scheduler.
func Reserve(ctx context.Context, row IdempotencyRow) (existing IdempotencyRow, acquired bool, err error) {
	err = db.WithinTx(ctx, func(ctx context.Context) error {
		result := automationDB(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "operation_id"}, {Name: "key_hash"}},
			DoUpdates: clause.AssignmentColumns([]string{"request_hash", "request_id", "started_at", "expires_at", "state", "response"}),
			Where: clause.Where{Exprs: []clause.Expression{
				clause.Lte{Column: clause.Column{Table: row.TableName(), Name: "expires_at"}, Value: row.StartedAt},
			}},
		}).Create(&row)
		if result.Error != nil {
			return result.Error
		}
		acquired = result.RowsAffected == 1
		if acquired {
			return nil
		}
		return reservation(ctx, row).Take(&existing).Error
	})
	return existing, acquired, err
}

// FinishReservation only finalizes the attempt that originally acquired the key.
func FinishReservation(ctx context.Context, row IdempotencyRow, state, response string) error {
	query := reservation(ctx, row).Where("request_id = ? AND state = ?", row.RequestID, Processing)
	if state == "" {
		return query.Delete(&IdempotencyRow{}).Error
	}
	result := query.Model(&IdempotencyRow{}).Updates(map[string]any{"state": state, "response": response})
	if result.Error == nil && result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

// PruneIdempotency removes keys whose retention window has ended.
func PruneIdempotency(ctx context.Context, now time.Time) (int64, error) {
	result := automationDB(ctx).Where("expires_at <= ?", now).Delete(&IdempotencyRow{})
	return result.RowsAffected, result.Error
}
