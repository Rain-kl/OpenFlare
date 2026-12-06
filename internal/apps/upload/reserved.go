// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"context"
	"fmt"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload/internal/store"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// RemoveReservedUpload locks and soft-deletes a domain-managed upload matching expectedType,
// updating incremental upload statistics inside the active context transaction.
func RemoveReservedUpload(ctx context.Context, uploadID uint64, expectedType string) (bool, error) {
	var removed bool
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		conn := db.DB(txCtx)
		stored, err := store.GetUploadByIDForUpdateTx(conn, uploadID)
		if err != nil {
			return err
		}
		if stored.Type != expectedType {
			return fmt.Errorf("reserved upload %d has unexpected type %q", uploadID, stored.Type)
		}
		removed, err = removeLockedTx(conn, &stored)
		return err
	})
	return removed, err
}

// VerifyReservedUploadUsed row-locks uploadID inside the active transaction and verifies
// that it is active (used), belongs to expectedType, and matches the expected digest and size.
func VerifyReservedUploadUsed(ctx context.Context, uploadID uint64, expectedType, expectedHash string, expectedSize int64) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		conn := db.DB(txCtx)
		stored, err := store.GetUploadByIDForUpdateTx(conn, uploadID)
		if err != nil {
			return err
		}
		if stored.Type != expectedType || stored.Status != model.UploadStatusUsed ||
			stored.Hash != expectedHash || stored.FileSize != expectedSize {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

// ReservedUploadState is the locked metadata a domain needs to verify a managed upload.
type ReservedUploadState struct {
	ID        uint64
	UserID    uint64
	Type      string
	Status    model.UploadStatus
	CreatedAt time.Time
	Metadata  model.UploadMetadata
}

// LockReservedUploads reads and locks the requested uploads in ascending order inside the caller's transaction.
func LockReservedUploads(ctx context.Context, ids ...uint64) ([]ReservedUploadState, error) {
	rows, err := store.LockReservedUploads(ctx, ids)
	if err != nil {
		return nil, err
	}
	states := make([]ReservedUploadState, 0, len(rows))
	for _, row := range rows {
		states = append(states, ReservedUploadState{
			ID: row.ID, UserID: row.UserID, Type: row.Type, Status: row.Status,
			CreatedAt: row.CreatedAt, Metadata: row.Metadata,
		})
	}
	return states, nil
}
