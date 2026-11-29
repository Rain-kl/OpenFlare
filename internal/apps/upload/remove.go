// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"

	"gorm.io/gorm"

	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/repository"
)

// Remove soft-deletes an ordinary upload and decrements incremental stats once.
func Remove(ctx context.Context, uploadID uint64) (model.Upload, error) {
	return remove(ctx, 0, uploadID, false)
}

// RemoveOwned soft-deletes an ordinary upload owned by userID and decrements incremental stats once.
func RemoveOwned(ctx context.Context, userID, uploadID uint64) (model.Upload, error) {
	return remove(ctx, userID, uploadID, true)
}

func remove(ctx context.Context, userID, uploadID uint64, owned bool) (model.Upload, error) {
	if readOnly(ctx) {
		return model.Upload{}, ErrIngestStorageReadOnly
	}

	var upload model.Upload
	// Multi-step: FOR UPDATE lock + ownership/type checks + soft-delete + stats delta.
	if err := repository.RunInTransaction(ctx, func(tx *gorm.DB) error {
		locked, err := repository.GetUploadByIDForUpdateTx(tx, uploadID)
		if err != nil {
			return err
		}
		if owned && locked.UserID != userID {
			return ErrIngestForbidden
		}
		if locked.Type == ReservedPagesDeploymentType {
			return ErrReservedUploadType
		}
		if _, err := RemoveLockedTx(tx, &locked); err != nil {
			return err
		}
		upload = locked
		return nil
	}); err != nil {
		return model.Upload{}, err
	}

	InvalidateUploadMetaCache(ctx, uploadID)
	upload.Status = model.UploadStatusDeleted
	return upload, nil
}

// RemoveLockedTx performs the idempotent active-to-deleted transition for a row
// that the caller has already locked in its surrounding transaction.
func RemoveLockedTx(tx *gorm.DB, upload *model.Upload) (bool, error) {
	rowsAffected, err := repository.SoftDeleteUploadTx(tx, upload)
	if err != nil {
		return false, err
	}
	if rowsAffected == 0 {
		return false, nil
	}
	if err := applyUploadStatsDeltaTx(tx, upload, -1); err != nil {
		return false, err
	}
	upload.Status = model.UploadStatusDeleted
	return true, nil
}
