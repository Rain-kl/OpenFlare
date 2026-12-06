// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pages

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	cpidentity "github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/pagesarchive"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

const (
	pagesMaxDeploymentFiles      = 1000
	defaultPagesMaxPackageSizeMB = 100
	maxPagesMaxPackageSizeMB     = 2048
	defaultPagesMaxHistoryCount  = 20
	defaultPagesEntryFile        = "index.html"
	defaultPagesFallbackPath     = "/index.html"
	pagesIngestMarkerKey         = "pages_ingest_marker"
	pagesIngestMarkerV2          = "pages_deployment_v2"
	pagesProjectIDMetadataKey    = "pages_project_id"
	pagesSourceIDMetadataKey     = "pages_source_id"
	pagesMaxPathLength           = 512
	bytesPerMiB                  = 1024 * 1024
	pagesExtractedSizeMultiplier = 4
	pagesMinExtractedSizeBytes   = 100 * bytesPerMiB
)

var pagesSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,126}[a-z0-9]$|^[a-z0-9]$`)

type deploymentManifest struct {
	Files     []store.PagesDeploymentFile
	FileCount int
	TotalSize int64
	EntryFile string
	Format    pagesarchive.Format
}

type pagesLimits struct {
	PackageBytes   int64
	ExtractedBytes int64
	MaxFiles       int
	HistoryCount   int
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "unique")
}

func resolvePagesLimits(ctx context.Context) pagesLimits {
	packageMB := defaultPagesMaxPackageSizeMB
	if value, err := settings.GetIntByKey(ctx, model.ConfigKeyPagesMaxPackageSizeMB); err == nil && value > 0 {
		packageMB = value
	}
	if packageMB > maxPagesMaxPackageSizeMB {
		packageMB = maxPagesMaxPackageSizeMB
	}

	historyCount := defaultPagesMaxHistoryCount
	if value, err := settings.GetIntByKey(ctx, model.ConfigKeyPagesMaxHistoryCount); err == nil {
		historyCount = max(value, 0)
	}

	packageBytes := int64(packageMB) * bytesPerMiB
	extractedBytes := max(packageBytes*pagesExtractedSizeMultiplier, pagesMinExtractedSizeBytes)

	return pagesLimits{
		PackageBytes:   packageBytes,
		ExtractedBytes: extractedBytes,
		MaxFiles:       pagesMaxDeploymentFiles,
		HistoryCount:   historyCount,
	}
}

func normalizePagesSlug(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	var builder strings.Builder
	lastDash := false
	for _, r := range value {
		valid := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if valid {
			builder.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			builder.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(builder.String(), "-")
}

func validateAndNormalizePagesRootDir(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if len(value) > pagesMaxPathLength {
		return "", errors.New("pages root directory must not exceed 512 characters")
	}
	normalized, err := pagesarchive.NormalizeLogicalPath(value, true)
	if err != nil {
		return "", fmt.Errorf("invalid Pages root directory: %w", err)
	}
	return normalized, nil
}

func normalizePagesFallbackPath(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = defaultPagesFallbackPath
	}
	if len(value) > pagesMaxPathLength {
		return "", errors.New("SPA fallback path must not exceed 512 characters")
	}
	if !strings.HasPrefix(value, "/") {
		return "", errors.New("SPA fallback path must start with /")
	}
	if value == "/" || strings.HasSuffix(value, "/") {
		return "", errors.New("SPA fallback path must point to a specific file")
	}
	if strings.Contains(value, "\\") || strings.ContainsAny(value, "\"';") {
		return "", errors.New("SPA fallback path contains unsupported characters")
	}
	for _, r := range value {
		if r <= 0x20 || r == 0x7f {
			return "", errors.New("SPA fallback path must not contain whitespace or control characters")
		}
	}
	for segment := range strings.SplitSeq(value, "/") {
		if segment == "." || segment == ".." {
			return "", errors.New("SPA fallback path must not contain . or .. segments")
		}
	}
	cleaned := path.Clean(value)
	if cleaned == "." || !strings.HasPrefix(cleaned, "/") {
		return "", errors.New("invalid SPA fallback path")
	}
	if cleaned == "/" || strings.HasSuffix(cleaned, "/") {
		return "", errors.New("SPA fallback path must point to a specific file")
	}
	return cleaned, nil
}

func normalizeStoredPagesFallbackPath(value string) string {
	normalized, err := normalizePagesFallbackPath(value)
	if err != nil {
		return defaultPagesFallbackPath
	}
	return normalized
}

func validateAndNormalizePagesEntryFile(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = defaultPagesEntryFile
	}
	if len(value) > pagesMaxPathLength {
		return "", errors.New("pages entry file must not exceed 512 characters")
	}
	normalized, err := pagesarchive.NormalizeLogicalPath(value, false)
	if err != nil {
		return "", fmt.Errorf("invalid Pages entry file: %w", err)
	}
	return normalized, nil
}

func persistPagesUploadTemp(fileHeader *multipart.FileHeader, maxPackageBytes int64) (string, string, int64, pagesarchive.Format, error) {
	format, ok := pagesarchive.DetectFormatFromName(fileHeader.Filename)
	if !ok {
		return "", "", 0, "", newValidationError(errPagesPackageUnsupported)
	}
	file, err := fileHeader.Open()
	if err != nil {
		return "", "", 0, "", err
	}
	defer func() { _ = file.Close() }()
	temp, err := os.CreateTemp("", "openflare-pages-*."+safeTempSuffix(format))
	if err != nil {
		return "", "", 0, "", err
	}
	defer func() { _ = temp.Close() }()
	hash := sha256.New()
	limited := io.LimitReader(file, maxPackageBytes+1)
	written, err := io.Copy(io.MultiWriter(temp, hash), limited)
	if err != nil {
		_ = os.Remove(temp.Name())
		return "", "", 0, "", err
	}
	if written > maxPackageBytes {
		_ = os.Remove(temp.Name())
		return "", "", 0, "", fmt.Errorf("pages deployment archive must not exceed %d MiB", maxPackageBytes/bytesPerMiB)
	}
	return temp.Name(), hex.EncodeToString(hash.Sum(nil)), written, format, nil
}

func safeTempSuffix(format pagesarchive.Format) string {
	switch format {
	case pagesarchive.FormatTarGz:
		return "tar.gz"
	case pagesarchive.FormatTarXz:
		return "tar.xz"
	case pagesarchive.FormatTarBz2:
		return "tar.bz2"
	case pagesarchive.FormatSevenZip:
		return "7z"
	case pagesarchive.FormatTar:
		return "tar"
	case pagesarchive.FormatZip:
		return "zip"
	default:
		return "zip"
	}
}

func pagesLegacyRelativeCandidates(project *store.PagesProject, deployment *store.PagesDeployment) []string {
	if project == nil || deployment == nil {
		return nil
	}
	slug := strings.TrimSpace(project.Slug)
	checksum := strings.TrimSpace(deployment.Checksum)
	if slug == "" || checksum == "" {
		return nil
	}
	// Legacy artifacts were always stored as .zip.
	fileName := checksum + ".zip"
	return []string{
		filepath.Join("artifacts", slug, fileName),
		filepath.Join("pages", "artifacts", slug, fileName),
		filepath.Join("data", "pages", "artifacts", slug, fileName),
	}
}

func ingestPagesDeploymentPackage(
	ctx context.Context,
	localPath string,
	checksum string,
	projectID uint,
	fileName string,
	format pagesarchive.Format,
) (upload.IngestResult, error) {
	return ingestPagesDeploymentPackageWithSource(ctx, localPath, checksum, projectID, 0, fileName, format)
}

func ingestPagesDeploymentPackageWithSource(
	ctx context.Context,
	localPath string,
	checksum string,
	projectID uint,
	sourceID uint,
	fileName string,
	format pagesarchive.Format,
) (upload.IngestResult, error) {
	systemUserID := cpidentity.GetSystemUser(ctx).ID
	accessMode := 0
	extension := pagesarchive.NormalizeNameExtension(fileName, format)
	extra := map[string]any{
		pagesIngestMarkerKey:      pagesIngestMarkerV2,
		pagesProjectIDMetadataKey: strconv.FormatUint(uint64(projectID), 10),
	}
	if sourceID != 0 {
		extra[pagesSourceIDMetadataKey] = strconv.FormatUint(uint64(sourceID), 10)
	}
	return upload.IngestFromLocalPath(ctx, localPath, upload.IngestRequest{
		UserID:             systemUserID,
		FileName:           fileName,
		MimeType:           pagesarchive.MIMEType(format),
		Extension:          extension,
		Hash:               checksum,
		Type:               upload.ReservedPagesDeploymentType,
		AccessMode:         &accessMode,
		SkipExtensionCheck: true,
		Policy:             upload.PolicyDedupNewRecord,
		Metadata: model.UploadMetadata{
			Extra: extra,
		},
	})
}

func removeDeploymentArtifact(ctx context.Context, projectID uint, deployment *store.PagesDeployment) {
	if deployment == nil {
		return
	}
	for _, id := range []uint64{deployment.UploadID, deployment.OFPDUploadID} {
		if err := removePagesUploadIfUnreferenced(ctx, projectID, id); err != nil {
			logger.WarnF(ctx, "[Pages] remove deployment artifact failed: deployment_id=%d upload_id=%d error=%v", deployment.ID, id, err)
		}
	}
}

// removePagesUploadIfUnreferenced soft-deletes a reserved Pages upload only
// after locking its project (when present), locking the upload, and rechecking
// deployment references in the same transaction.
func removePagesUploadIfUnreferenced(ctx context.Context, projectID uint, uploadID uint64) error {
	if uploadID == 0 {
		return nil
	}
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		if projectID != 0 {
			if _, projectErr := store.LockPagesProjectByIDTx(txCtx, projectID); projectErr != nil &&
				!errors.Is(projectErr, gorm.ErrRecordNotFound) {
				return projectErr
			}
		}

		records, err := upload.LockReservedUploads(txCtx, uploadID)
		if err != nil || len(records) == 0 {
			return err
		}
		if records[0].Type != upload.ReservedPagesDeploymentType {
			return fmt.Errorf("pages deployment archive upload type mismatch: %s", records[0].Type)
		}
		referenced, err := store.HasUploadReference(txCtx, uploadID)
		if err != nil || referenced {
			return err
		}
		_, err = upload.RemoveReservedUpload(txCtx, uploadID, upload.ReservedPagesDeploymentType)
		return err
	})
	// Always invalidate after transaction completion, including idempotent no-op,
	// so a prior post-commit cache interruption can heal on retry.
	upload.InvalidateUploadMetaCache(ctx, uploadID)
	return err
}

func lockUsedPagesUpload(ctx context.Context, uploadID uint64) error {
	records, err := upload.LockReservedUploads(ctx, uploadID)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return gorm.ErrRecordNotFound
	}
	if records[0].Status != model.UploadStatusUsed || records[0].Type != upload.ReservedPagesDeploymentType {
		return newNotFoundError(errPagesPackageUploadMissing)
	}
	return nil
}

func inspectPagesPackage(packagePath string, format pagesarchive.Format, rootDir string, entryFile string, limits pagesLimits) (*deploymentManifest, error) {
	archiveManifest, err := pagesarchive.InspectFile(packagePath, format, pagesarchive.InspectOptions{
		RootDir:     rootDir,
		EntryFile:   entryFile,
		VerifySizes: true,
		Limits: pagesarchive.Limits{
			MaxFiles:      limits.MaxFiles,
			MaxFileBytes:  limits.ExtractedBytes,
			MaxTotalBytes: limits.ExtractedBytes,
		},
	})
	if err != nil {
		return nil, mapPagesArchiveError(err)
	}
	manifest := &deploymentManifest{
		Files:     make([]store.PagesDeploymentFile, 0, len(archiveManifest.Files)),
		FileCount: archiveManifest.FileCount,
		TotalSize: archiveManifest.TotalSize,
		EntryFile: entryFile,
		Format:    format,
	}
	for _, file := range archiveManifest.Files {
		manifest.Files = append(manifest.Files, store.PagesDeploymentFile{
			Path:     file.Path,
			Size:     file.Size,
			Checksum: file.Checksum,
		})
	}
	return manifest, nil
}

func mapPagesArchiveError(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	switch {
	case strings.Contains(message, "unsupported pages package format"):
		return newValidationError(errPagesPackageUnsupported)
	case strings.Contains(message, "open zip"), strings.Contains(message, "open gzip"),
		strings.Contains(message, "open xz"), strings.Contains(message, "open 7z"),
		strings.Contains(message, "read tar"):
		return newValidationError(errPagesPackageInvalid)
	case strings.Contains(message, "empty"):
		return newValidationError(errPagesPackageEmpty)
	case strings.Contains(message, "missing entry file"):
		return err
	case strings.Contains(message, "file count exceeds"):
		return fmt.Errorf("pages deployment must not contain more than %d files", pagesMaxDeploymentFiles)
	case strings.Contains(message, "extracted size exceeds"):
		return newValidationError(errPagesPackageExtractedTooLarge)
	case strings.Contains(message, "file too large"), strings.Contains(message, "size out of bounds"):
		return newValidationError(errPagesPackageFileTooLarge)
	case strings.Contains(message, "symlink"):
		return err
	case strings.Contains(message, "absolute path"), strings.Contains(message, "escapes directory"):
		return err
	default:
		return err
	}
}

func packageDownloadName(deploymentID uint, fileName string, contentType string) string {
	if format, ok := pagesarchive.DetectFormatFromName(fileName); ok {
		return fmt.Sprintf("pages-deployment-%d.%s", deploymentID, pagesarchive.Extension(format))
	}
	// Fall back by content type.
	switch strings.ToLower(strings.TrimSpace(contentType)) {
	case "application/gzip", "application/x-gzip":
		return fmt.Sprintf("pages-deployment-%d.tar.gz", deploymentID)
	case "application/x-xz":
		return fmt.Sprintf("pages-deployment-%d.tar.xz", deploymentID)
	case "application/x-bzip2":
		return fmt.Sprintf("pages-deployment-%d.tar.bz2", deploymentID)
	case "application/x-7z-compressed":
		return fmt.Sprintf("pages-deployment-%d.7z", deploymentID)
	case "application/x-tar":
		return fmt.Sprintf("pages-deployment-%d.tar", deploymentID)
	default:
		return fmt.Sprintf("pages-deployment-%d.zip", deploymentID)
	}
}
