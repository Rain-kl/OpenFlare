// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// ErrUploadRangeUnsupported indicates that the active upload store cannot serve range reads.
var ErrUploadRangeUnsupported = errors.New("upload storage does not support random reads")

// GetActiveUpload loads an active upload record by ID through the upload metadata cache path.
func GetActiveUpload(ctx context.Context, uploadID uint64) (model.Upload, error) {
	if uploadID == 0 {
		return model.Upload{}, errors.New("upload id is required")
	}
	return GetUploadByID(ctx, uploadID)
}

// OpenStoredUpload opens the stored object for an active upload record.
func OpenStoredUpload(ctx context.Context, uploadID uint64) (OpenedUploadObject, error) {
	record, err := GetActiveUpload(ctx, uploadID)
	if err != nil {
		return OpenedUploadObject{}, err
	}
	obj, err := openStoredObject(ctx, &record)
	if err != nil {
		return OpenedUploadObject{}, err
	}
	return OpenedUploadObject{
		Body:          obj.Body,
		ContentType:   obj.ContentType,
		ContentLength: obj.ContentLength,
		Upload:        record,
	}, nil
}

// OpenStoredUploadRange reads an exact interval using already resolved upload metadata.
func OpenStoredUploadRange(ctx context.Context, record model.Upload, offset, length int64) (OpenedUploadObject, error) {
	if record.ID == 0 || strings.TrimSpace(record.FilePath) == "" {
		return OpenedUploadObject{}, errors.New("upload record is required")
	}
	_, backend, err := objectstore.Active(ctx)
	if err != nil {
		return OpenedUploadObject{}, err
	}
	obj, err := objectstore.GetRange(ctx, backend, record.FilePath, objectstore.ByteRange{
		Offset: offset, Length: length, Size: record.FileSize,
	})
	if errors.Is(err, objectstore.ErrRangeUnsupported) {
		return OpenedUploadObject{}, ErrUploadRangeUnsupported
	}
	if err != nil {
		return OpenedUploadObject{}, err
	}
	return OpenedUploadObject{
		Body:          obj.Body,
		ContentType:   obj.ContentType,
		ContentLength: obj.ContentLength,
		Upload:        record,
	}, nil
}

// PresignStoredUploadRead delegates delivery of one verified immutable upload.
func PresignStoredUploadRead(ctx context.Context, record model.Upload, ttl time.Duration) (string, error) {
	if record.ID == 0 || strings.TrimSpace(record.FilePath) == "" || ttl <= 0 {
		return "", errors.New("invalid upload read grant")
	}
	_, backend, err := objectstore.Active(ctx)
	if err != nil {
		return "", err
	}
	return objectstore.PresignRead(ctx, backend, record.FilePath, ttl)
}

func readOnly(ctx context.Context) bool {
	state := loadMigrationAccessState(ctx)
	if state.LoadErr != nil {
		logger.ErrorF(ctx, "Failed to read storage maintenance state: %v", state.LoadErr)
		return true
	}
	return state.ReadOnly
}

func openStoredObject(ctx context.Context, upload *model.Upload) (*objectstore.Object, error) {
	if upload == nil || strings.TrimSpace(upload.FilePath) == "" {
		return nil, errors.New("upload file path is required")
	}
	_, backend, err := objectstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	if upload.Type == model.DatabaseBackupUploadType {
		return objectstore.GetFromOrigin(ctx, backend, upload.FilePath)
	}
	return backend.Get(ctx, upload.FilePath)
}
