// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"errors"
	"strings"

	"github.com/Rain-kl/Wavelet/internal/infra/objectstore"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/pkg/logger"
)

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
	return backend.Get(ctx, upload.FilePath)
}
