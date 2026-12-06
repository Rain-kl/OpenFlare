// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package upload 提供文件上传、存储管理、访问服务与统计功能
package upload

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

// ErrUnsupportedFormat is returned when an upload extension violates the configured allowlist.
const ErrUnsupportedFormat = "only JPG, PNG and WEBP images are supported"

const (
	errNoFileSelected                  = "Select a file to upload"
	errProcessFileFailed               = "Failed to process file"
	errSaveFileFailedMsg               = "failed to save file"
	errOpenFileFailed                  = "Failed to open file"
	errSaveUploadRecordFailed          = "Failed to save upload record"
	errGenericFileTooLarge             = "File size must not exceed 32 MB"
	errFileContentExtensionMismatch    = "File content does not match its extension and may be unsafe"
	errInvalidMetadataJSON             = "Invalid metadata JSON format"
	errInvalidAccessMode               = "Invalid access_mode parameter"
	errInvalidFileID                   = "Invalid file ID"
	errFileNotFound                    = "File record was not found"
	errStoredFileNotFound              = "File was not found"
	errQueryUploadRecordFailed         = "Failed to query file record"
	errInvalidBatchDownloadRequest     = "Failed to bind parameters; provide a valid array of file IDs"
	errInvalidIDValueFormat            = "Invalid ID value: %s"
	errRetrieveUploadRecordsFailed     = "Failed to retrieve file records"
	errNoValidFilesForArchive          = "No valid file records were found to archive"
	errInvalidParams                   = "invalid parameters"
	errQueryFileListFailed             = "Failed to query file list"
	errQueryUploadTypesFailed          = "Failed to query file types"
	errQueryFileStatsFailed            = "Failed to query file statistics"
	errDeleteFileFailed                = "Failed to delete file"
	errUpdateFileFailed                = "Failed to update file record"
	errForbidden                       = "Operation not permitted"
	errReservedUploadTypeMsg           = "system-reserved file types cannot be managed through the generic file API"
	errStorageReadOnly                 = "storage migration maintenance is active; files are read-only"
	errQueryUnusedUploadsFailed        = "failed to query unused uploads: %w"
	errImageCacheWarmupPayloadRequired = "image cache warmup parameters must not be empty"
	errInvalidImageCacheWarmupPayload  = "invalid image cache warmup parameters: %w"
	errInvalidImageCacheWarmupQuality  = "image quality must be low, medium or high"
	errParseImageCacheWarmupPayload    = "failed to parse image cache warmup parameters: %w"
	errQueryImagesForCacheWarmup       = "failed to query images for cache warmup: %w"
)

var (
	// ErrIngestForbidden indicates the caller is not allowed to mutate the upload record.
	ErrIngestForbidden = errors.New("upload forbidden")
	// ErrReservedUploadType indicates that a generic mutation targeted a domain-reserved upload type.
	ErrReservedUploadType = errors.New(errReservedUploadTypeMsg)
	// ErrIngestStorageReadOnly indicates the storage backend is in migration read-only mode.
	ErrIngestStorageReadOnly = errors.New(errStorageReadOnly)

	errUnsupportedFormat = errors.New(ErrUnsupportedFormat)
	errSaveFileFailed    = errors.New(errSaveFileFailedMsg)
)

type apiError struct {
	status int
	msg    string
	err    error
}

func (e *apiError) Error() string {
	if e.err != nil {
		return e.err.Error()
	}
	return e.msg
}

func (e *apiError) Unwrap() error {
	return e.err
}

func badRequestError(msg string) error {
	return &apiError{status: http.StatusBadRequest, msg: msg}
}

func unauthorizedError(msg string) error {
	return &apiError{status: http.StatusUnauthorized, msg: msg}
}

func forbiddenError(msg string) error {
	return &apiError{status: http.StatusForbidden, msg: msg}
}

func notFoundError(msg string) error {
	return &apiError{status: http.StatusNotFound, msg: msg}
}

func conflictError(msg string) error {
	return &apiError{status: http.StatusConflict, msg: msg}
}

func internalError(msg string, err error) error {
	return &apiError{status: http.StatusInternalServerError, msg: msg, err: err}
}

func abortUploadError(c *gin.Context, err error) {
	var apiErr *apiError
	if !errors.As(err, &apiErr) {
		logger.ErrorF(c.Request.Context(), "Unexpected upload error: %v", err)
		response.AbortInternal(c, errQueryUploadRecordFailed)
		return
	}

	switch apiErr.status {
	case http.StatusBadRequest:
		response.AbortBadRequest(c, apiErr.msg)
	case http.StatusUnauthorized:
		response.AbortUnauthorized(c, apiErr.msg)
	case http.StatusForbidden:
		response.AbortForbidden(c, apiErr.msg)
	case http.StatusNotFound:
		response.AbortNotFound(c, apiErr.msg)
	case http.StatusConflict:
		response.AbortConflict(c, apiErr.msg)
	default:
		if apiErr.err != nil {
			logger.ErrorF(c.Request.Context(), "%s: %v", apiErr.msg, apiErr.err)
		}
		response.AbortInternal(c, apiErr.msg)
	}
}
