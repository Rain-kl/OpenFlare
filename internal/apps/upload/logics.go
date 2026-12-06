// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload/internal/store"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/model"
	appshared "github.com/Rain-kl/OpenFlare/internal/shared"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

type listFilesRequest struct {
	Page      int    `form:"page"`
	PageSize  int    `form:"page_size"`
	Keyword   string `form:"keyword"`
	Type      string `form:"type"`
	Extension string `form:"extension"`
	UserID    uint64 `form:"user_id"`
}

type listFilesResponse struct {
	Total    int64          `json:"total"`
	Page     int            `json:"page"`
	PageSize int            `json:"page_size"`
	Items    []model.Upload `json:"items"`
}

type updateMyFileRequest struct {
	FileName   string `json:"file_name" binding:"max=255"`
	AccessMode *int   `json:"access_mode" binding:"omitempty,oneof=0 1"`
}

type batchDownloadRequest struct {
	IDs []string `json:"ids" binding:"required,min=1,max=100"`
}

type multipartUploadInput struct {
	UserID        uint64
	FileName      string
	ReportedSize  int64
	HeaderMIME    string
	Reader        io.Reader
	UploadType    string
	AccessModeRaw string
	MetadataRaw   string
	UserAgent     string
	ClientIP      string
}

type batchArchiveEntry struct {
	Upload      model.Upload
	ArchiveName string
}

func processMultipartUpload(ctx context.Context, input multipartUploadInput) (model.Upload, error) {
	if input.ReportedSize > maxUploadSize {
		return model.Upload{}, badRequestError(errGenericFileTooLarge)
	}

	origName := input.FileName
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(origName), "."))
	if ext == "" {
		ext = "bin"
	}

	tmpFile, err := os.CreateTemp("", "openflare-upload-*")
	if err != nil {
		return model.Upload{}, internalError(errProcessFileFailed, err)
	}
	defer func() {
		tmpName := tmpFile.Name()
		_ = tmpFile.Close()
		_ = os.Remove(tmpName)
	}()

	hashWriter := sha256.New()
	limited := io.LimitReader(input.Reader, maxUploadSize+1)
	size, err := io.Copy(tmpFile, io.TeeReader(limited, hashWriter))
	if err != nil {
		return model.Upload{}, badRequestError(errProcessFileFailed)
	}
	if size > maxUploadSize {
		return model.Upload{}, badRequestError(errGenericFileTooLarge)
	}
	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return model.Upload{}, internalError(errProcessFileFailed, err)
	}

	fileHash := hex.EncodeToString(hashWriter.Sum(nil))
	mimeType := detectMimeTypeFromReader(tmpFile, input.HeaderMIME, size)
	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return model.Upload{}, internalError(errProcessFileFailed, err)
	}

	if isImageExtension(ext) && !strings.HasPrefix(strings.ToLower(mimeType), "image/") {
		return model.Upload{}, badRequestError(errFileContentExtensionMismatch)
	}

	uploadType := input.UploadType
	if uploadType == "" {
		uploadType = defaultUploadType
	}
	if isReservedUploadType(uploadType) || uploadType == model.DatabaseBackupUploadType {
		return model.Upload{}, conflictError(errReservedUploadTypeMsg)
	}

	accessMode, err := parseUploadAccessMode(uploadType, input.AccessModeRaw)
	if err != nil {
		return model.Upload{}, err
	}

	meta, err := parseUploadMetadata(input.MetadataRaw, mimeType, input.UserAgent, input.ClientIP)
	if err != nil {
		return model.Upload{}, err
	}

	result, err := Ingest(ctx, IngestRequest{
		UserID:     input.UserID,
		Reader:     tmpFile,
		Size:       size,
		FileName:   origName,
		MimeType:   mimeType,
		Extension:  ext,
		Hash:       fileHash,
		Type:       uploadType,
		AccessMode: &accessMode,
		Metadata:   meta,
		Policy:     PolicyDedupNewRecord,
	})
	if err != nil {
		return model.Upload{}, mapIngestError(ctx, err)
	}

	return result.Upload, nil
}

func mapIngestError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, ErrIngestStorageReadOnly):
		return conflictError(errStorageReadOnly)
	case errors.Is(err, errUnsupportedFormat):
		return badRequestError(ErrUnsupportedFormat)
	case errors.Is(err, errSaveFileFailed):
		return badRequestError(errSaveFileFailedMsg)
	default:
		logger.ErrorF(ctx, "Failed to save upload record: %v", err)
		return internalError(errSaveUploadRecordFailed, err)
	}
}

func parseUploadAccessMode(uploadType, raw string) (int, error) {
	if raw == "" {
		if uploadType == defaultPublicUploadType {
			return 1, nil
		}
		return 0, nil
	}
	accessMode, err := strconv.Atoi(raw)
	if err != nil || (accessMode != 0 && accessMode != 1) {
		return 0, badRequestError(errInvalidAccessMode)
	}
	return accessMode, nil
}

func parseUploadMetadata(raw, mimeType, userAgent, clientIP string) (model.UploadMetadata, error) {
	var meta model.UploadMetadata
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &meta); err != nil {
			return meta, badRequestError(errInvalidMetadataJSON)
		}
	}
	meta.OriginalMime = mimeType
	meta.UserAgent = userAgent
	meta.ClientIP = clientIP
	return meta, nil
}

func detectMimeTypeFromReader(r io.Reader, headerContentType string, size int64) string {
	sniffLen := min(int64(detectContentBytes), size)
	header := make([]byte, sniffLen)
	n, _ := io.ReadFull(r, header)
	mimeType := http.DetectContentType(header[:n])
	if mimeType == "application/octet-stream" && headerContentType != "" {
		mimeType = headerContentType
	}
	return mimeType
}

func listUploadFiles(ctx context.Context, req listFilesRequest) (listFilesResponse, error) {
	if req.Page <= 0 {
		req.Page = defaultListPage
	}
	if req.PageSize <= 0 || req.PageSize > maxListPageSize {
		req.PageSize = defaultListPageSize
	}

	total, items, err := store.ListUploads(ctx, store.UploadListFilter{
		UserID:    req.UserID,
		Keyword:   req.Keyword,
		Type:      req.Type,
		Extension: req.Extension,
		Page:      req.Page,
		PageSize:  req.PageSize,
	})
	if err != nil {
		logger.ErrorF(ctx, "Failed to query upload files: %v", err)
		return listFilesResponse{}, internalError(errQueryFileListFailed, err)
	}

	return listFilesResponse{
		Total:    total,
		Page:     req.Page,
		PageSize: req.PageSize,
		Items:    items,
	}, nil
}

func deleteUpload(ctx context.Context, uploadID uint64) error {
	if _, err := Remove(ctx, uploadID); err != nil {
		return mapMutationError(ctx, err, errDeleteFileFailed)
	}
	return nil
}

func deleteOwnedUpload(ctx context.Context, userID, uploadID uint64) error {
	if _, err := RemoveOwned(ctx, userID, uploadID); err != nil {
		return mapMutationError(ctx, err, errDeleteFileFailed)
	}
	return nil
}

func updateOwnedUpload(ctx context.Context, userID, uploadID uint64, req updateMyFileRequest) (model.Upload, error) {
	if readOnly(ctx) {
		return model.Upload{}, conflictError(errStorageReadOnly)
	}

	upload, err := store.GetActiveUploadByID(ctx, uploadID)
	if err != nil {
		return model.Upload{}, mapMutationError(ctx, err, errUpdateFileFailed)
	}
	if upload.UserID != userID {
		return model.Upload{}, forbiddenError(errForbidden)
	}

	if upload.Type == ReservedComputeDeploymentType {
		return model.Upload{}, conflictError(errReservedUploadTypeMsg)
	}

	updates := make(map[string]any)
	if req.FileName != "" {
		updates["file_name"] = safeArchiveEntryName(req.FileName)
	}
	if req.AccessMode != nil {
		updates["access_mode"] = *req.AccessMode
	}
	if len(updates) == 0 {
		return upload, nil
	}

	if err := store.UpdateUpload(ctx, &upload, updates); err != nil {
		logger.ErrorF(ctx, "Failed to update upload record %d: %v", uploadID, err)
		return model.Upload{}, internalError(errUpdateFileFailed, err)
	}
	if name, ok := updates["file_name"].(string); ok {
		upload.FileName = name
	}
	if mode, ok := updates["access_mode"].(int); ok {
		upload.AccessMode = mode
	}
	InvalidateUploadMetaCache(ctx, uploadID)
	return upload, nil
}

func mapMutationError(ctx context.Context, err error, fallbackMsg string) error {
	switch {
	case errors.Is(err, ErrIngestStorageReadOnly):
		return conflictError(errStorageReadOnly)
	case errors.Is(err, ErrReservedUploadType):
		return conflictError(errReservedUploadTypeMsg)
	case errors.Is(err, gorm.ErrRecordNotFound):
		return notFoundError(errFileNotFound)
	case errors.Is(err, ErrIngestForbidden):
		return forbiddenError(errForbidden)
	default:
		logger.ErrorF(ctx, "%s: %v", fallbackMsg, err)
		return internalError(fallbackMsg, err)
	}
}

func listDistinctUploadTypes(ctx context.Context) ([]string, error) {
	types, err := store.ListDistinctUploadTypes(ctx)
	if err != nil {
		logger.ErrorF(ctx, "Failed to query distinct upload types: %v", err)
		return nil, internalError(errQueryUploadTypesFailed, err)
	}
	sort.Strings(types)
	return types, nil
}

func resolveUploadForServe(ctx context.Context, uploadID uint64, resolveViewer func() *identity.User) (model.Upload, error) {
	upload, err := GetUploadByID(ctx, uploadID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.Upload{}, notFoundError(errFileNotFound)
		}
		logger.ErrorF(ctx, "Failed to load upload record %d: %v", uploadID, err)
		return model.Upload{}, internalError(errQueryUploadRecordFailed, err)
	}

	if err := authorizeUploadAccess(ctx, &upload, resolveViewer); err != nil {
		return model.Upload{}, unauthorizedError(appshared.UnAuthorized)
	}
	return upload, nil
}

func resolveDownloadFileName(upload *model.Upload, quality string) string {
	fileName := upload.FileName
	if quality != imageQualityOrigin && isImageFile(upload.MimeType, upload.Extension) {
		ext := filepath.Ext(fileName)
		if ext != "" {
			return strings.TrimSuffix(fileName, ext) + ".webp"
		}
		return fileName + ".webp"
	}
	return fileName
}

func prepareBatchDownloadEntries(ctx context.Context, rawIDs []string, resolveViewer func() *identity.User) ([]batchArchiveEntry, error) {
	ids := make([]uint64, 0, len(rawIDs))
	for _, idStr := range rawIDs {
		id, err := httpx.ParseUint64(idStr)
		if err != nil || id == 0 {
			return nil, badRequestError(fmt.Sprintf(errInvalidIDValueFormat, idStr))
		}
		ids = append(ids, id)
	}

	uploads, err := store.ListUploadsByIDs(ctx, ids)
	if err != nil {
		logger.ErrorF(ctx, "Failed to retrieve uploads for batch download: %v", err)
		return nil, internalError(errRetrieveUploadRecordsFailed, err)
	}
	if len(uploads) == 0 {
		return nil, badRequestError(errNoValidFilesForArchive)
	}

	usedNames := make(map[string]int, len(uploads))
	entries := make([]batchArchiveEntry, 0, len(uploads))
	for _, upload := range uploads {
		if err := authorizeUploadAccess(ctx, &upload, resolveViewer); err != nil {
			logger.WarnF(ctx, "Batch download: skip file %d due to permission denied: %v", upload.ID, err)
			continue
		}
		entries = append(entries, batchArchiveEntry{
			Upload:      upload,
			ArchiveName: resolveUniqueArchiveEntryName(upload.FileName, usedNames),
		})
	}
	return entries, nil
}

func safeArchiveEntryName(fileName string) string {
	name := path.Base(strings.ReplaceAll(fileName, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	if name = strings.TrimRight(name, " ."); name == "" {
		return "file"
	}
	// ZIP archives can be extracted on Windows, where device names are reserved even with an extension.
	device, _, _ := strings.Cut(strings.ToUpper(name), ".")
	switch strings.TrimSpace(device) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "COM¹", "COM²", "COM³",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "LPT¹", "LPT²", "LPT³":
		return "_" + name
	}
	return name
}

func resolveUniqueArchiveEntryName(fileName string, usedNames map[string]int) string {
	fileName = safeArchiveEntryName(fileName)
	key := strings.ToLower(fileName)
	if usedNames[key] == 0 {
		usedNames[key] = 1
		return fileName
	}
	ext := filepath.Ext(fileName)
	base := strings.TrimSuffix(fileName, ext)
	for suffix := usedNames[key]; ; suffix++ {
		candidate := fmt.Sprintf("%s_%d%s", base, suffix, ext)
		candidateKey := strings.ToLower(candidate)
		if usedNames[candidateKey] == 0 {
			usedNames[candidateKey] = 1
			usedNames[key] = suffix + 1
			return candidate
		}
	}
}

func authorizeUploadAccess(ctx context.Context, upload *model.Upload, resolveViewer func() *identity.User) error {
	if upload.Type == model.DatabaseBackupUploadType {
		if viewer := resolveViewer(); viewer == nil || !viewer.IsAdmin {
			return ErrIngestForbidden
		}
		return nil
	}
	if upload.Type == ReservedComputeDeploymentType {
		return ErrReservedUploadType
	}
	if upload.AccessMode == 0 {
		viewer := resolveViewer()
		if viewer == nil {
			return errors.New("unauthorized: authentication required")
		}
		if viewer.IsAdmin || viewer.ID == upload.UserID {
			return nil
		}
		return errors.New("forbidden: cross-user access denied")
	}

	if !isFilePublic(ctx, upload.Type) && resolveViewer() == nil {
		return errors.New("unauthorized: authentication required")
	}
	return nil
}
