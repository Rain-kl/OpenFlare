// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload/internal/store"

	"gorm.io/gorm"

	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// Ingest stores or resolves an upload using the configured policy and side effects.
func Ingest(ctx context.Context, req IngestRequest) (IngestResult, error) {
	normalizeIngestRequest(&req)
	if req.Hash == "" {
		return IngestResult{}, errors.New("ingest hash is required")
	}
	if req.Reader == nil {
		return IngestResult{}, errors.New("ingest reader is required")
	}
	if req.Size < 0 {
		return IngestResult{}, errors.New("ingest size must be non-negative")
	}

	switch req.Policy {
	case PolicyDedupNewRecord, PolicyResolveExisting:
		return ingestWithHashPolicy(ctx, req)
	case PolicyCreate:
		return createNewUpload(ctx, req)
	default:
		return IngestResult{}, errors.New("unsupported ingest policy")
	}
}

func ingestWithHashPolicy(ctx context.Context, req IngestRequest) (IngestResult, error) {
	existing, err := store.FindReusableUploadByHash(ctx, req.Hash, req.Size)
	if err == nil {
		switch req.Policy {
		case PolicyResolveExisting:
			return IngestResult{
				Upload:   existing,
				Resolved: true,
			}, nil
		case PolicyDedupNewRecord:
			if readOnly(ctx) {
				return IngestResult{}, ErrIngestStorageReadOnly
			}
			return createDedupRecord(ctx, existing, req)
		case PolicyCreate:
			// 忽略已存在记录，走下方的新建流程。
		}
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return IngestResult{}, err
	}

	return createNewUpload(ctx, req)
}

func normalizeIngestRequest(req *IngestRequest) {
	req.Extension = strings.ToLower(strings.TrimSpace(req.Extension))
	if req.Extension == "" {
		req.Extension = "bin"
	}
	if req.Type == "" {
		req.Type = defaultUploadType
	}
	if req.Status == "" {
		req.Status = model.UploadStatusUsed
	}
}

func resolveDefaultAccessMode(uploadType string, explicit *int) int {
	if explicit != nil {
		return *explicit
	}
	if uploadType == defaultPublicUploadType {
		return 1
	}
	return 0
}

func validateAllowedExtension(ctx context.Context, ext string) error {
	sc, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyUploadAllowedExtensions)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if sc.Value == "" {
		return nil
	}

	allowedExts := strings.SplitSeq(strings.ToLower(sc.Value), ",")
	for allowedExt := range allowedExts {
		if strings.TrimSpace(allowedExt) == ext {
			return nil
		}
	}
	return errUnsupportedFormat
}

func defaultObjectKey(id uint64, ext string) string {
	return fmt.Sprintf("uploads/%s/%d.%s", time.Now().Format("2006/01/02"), id, ext)
}

func buildObjectKey(req IngestRequest, id uint64) string {
	if req.ObjectKeyFn != nil {
		return req.ObjectKeyFn(id, req.Extension)
	}
	return defaultObjectKey(id, req.Extension)
}

func storeObject(ctx context.Context, objectKey string, reader io.Reader, size int64, mimeType string, meta *model.UploadMetadata) (string, error) {
	if readOnly(ctx) {
		return "", ErrIngestStorageReadOnly
	}

	driver, backend, err := objectstore.Active(ctx)
	if err != nil {
		logger.ErrorF(ctx, "Failed to initialize active storage: %v", err)
		return "", errSaveFileFailed
	}

	result, err := backend.Put(ctx, objectKey, reader, size, mimeType)
	if err != nil {
		logger.ErrorF(ctx, "Failed to write to %s storage: %v", driver, err)
		return "", errSaveFileFailed
	}

	meta.Bucket = result.Bucket
	return result.Key, nil
}

func buildUploadRecord(id uint64, filePath string, metadata model.UploadMetadata, req IngestRequest) model.Upload {
	return model.Upload{
		ID:         id,
		UserID:     req.UserID,
		FileName:   req.FileName,
		FilePath:   filePath,
		FileSize:   req.Size,
		MimeType:   req.MimeType,
		Extension:  req.Extension,
		Hash:       req.Hash,
		Type:       req.Type,
		Status:     req.Status,
		AccessMode: resolveDefaultAccessMode(req.Type, req.AccessMode),
		Metadata:   metadata,
	}
}

func persistUploadRecord(ctx context.Context, upload *model.Upload, objectKey string, storedByRequest bool) error {
	if err := createUploadWithStats(ctx, upload); err != nil {
		if storedByRequest {
			cleanupUnpersistedObject(ctx, objectKey)
		}
		return err
	}
	SetUploadMetaCache(ctx, upload)
	return nil
}

func cleanupUnpersistedObject(ctx context.Context, objectKey string) {
	_, backend, err := objectstore.Active(ctx)
	if err != nil {
		logger.WarnF(ctx, "Failed to load active storage for orphan object cleanup (%s): %v", objectKey, err)
		return
	}
	if err := backend.Delete(ctx, objectKey); err != nil {
		logger.WarnF(ctx, "Failed to clean up upload object without a database record: %v", err)
	}
}

func createUploadWithStats(ctx context.Context, upload *model.Upload) error {
	// Multi-step: create upload row + apply incremental stats in one transaction.
	return store.RunInTransaction(ctx, func(tx *gorm.DB) error {
		if err := store.CreateUploadTx(tx, upload); err != nil {
			return err
		}
		return applyUploadStatsDeltaTx(tx, upload, 1)
	})
}

func createDedupRecord(ctx context.Context, existing model.Upload, req IngestRequest) (IngestResult, error) {
	metadata := req.Metadata
	metadata.Bucket = existing.Metadata.Bucket
	newUpload := buildUploadRecord(idgen.NextUint64ID(), existing.FilePath, metadata, req)
	if err := persistUploadRecord(ctx, &newUpload, existing.FilePath, false); err != nil {
		return IngestResult{}, err
	}
	logger.InfoF(ctx, "Upload deduplication succeeded ID: %d, Path: %s", newUpload.ID, existing.FilePath)
	return IngestResult{
		Upload:  newUpload,
		Created: true,
		Stored:  false,
	}, nil
}

func createNewUpload(ctx context.Context, req IngestRequest) (IngestResult, error) {
	if readOnly(ctx) {
		return IngestResult{}, ErrIngestStorageReadOnly
	}
	if !req.SkipExtensionCheck {
		if err := validateAllowedExtension(ctx, req.Extension); err != nil {
			return IngestResult{}, err
		}
	}

	id := idgen.NextUint64ID()
	objectKey := buildObjectKey(req, id)
	storedKey, err := storeObject(ctx, objectKey, req.Reader, req.Size, req.MimeType, &req.Metadata)
	if err != nil {
		return IngestResult{}, err
	}

	upload := buildUploadRecord(id, storedKey, req.Metadata, req)
	if err := persistUploadRecord(ctx, &upload, storedKey, true); err != nil {
		return IngestResult{}, err
	}

	return IngestResult{
		Upload:  upload,
		Created: true,
		Stored:  true,
	}, nil
}
