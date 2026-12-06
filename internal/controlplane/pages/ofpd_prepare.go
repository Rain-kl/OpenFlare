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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	cpidentity "github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/ofpd"
	"github.com/Rain-kl/OpenFlare/internal/openflare/pagesarchive"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	ofpdMediaType  = "application/octet-stream"
	ofpdRootOffset = "ofpd_root_offset"
	ofpdRootLength = "ofpd_root_length"
	ofpdRootHash   = "ofpd_root_sha256"
)

func prepareOFPD(ctx context.Context, deployment *store.PagesDeployment, token string) error {
	if err := ensureDeploymentUploadRecord(ctx, deployment); err != nil {
		return err
	}
	directory, err := os.MkdirTemp("", "openflare-ofpd-")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(directory); err != nil {
			logger.WarnF(ctx, "[Pages] remove OFPD staging directory: deployment_id=%d error=%v", deployment.ID, err)
		}
	}()
	archivePath := filepath.Join(directory, "source")
	if err := stageOFPDSource(ctx, deployment, archivePath); err != nil {
		return err
	}
	contentPath := filepath.Join(directory, "content")
	if err := pagesarchive.ExtractFile(archivePath, "", contentPath, pagesarchive.ExtractOptions{
		StripCommonRoot: true,
		EnforceLimits:   true,
		Limits: pagesarchive.Limits{
			MaxFiles: pagesMaxDeploymentFiles, MaxFileBytes: int64(ofpd.MaxContentSize), MaxTotalBytes: int64(ofpd.MaxContentSize),
		},
	}); err != nil {
		return err
	}
	artifactPath := filepath.Join(directory, "deployment.ofpd")
	descriptor, hash, err := writeOFPDArtifact(ctx, artifactPath, contentPath)
	if err != nil {
		return err
	}
	return registerOFPDArtifact(ctx, deployment, token, artifactPath, descriptor, hash)
}

func stageOFPDSource(ctx context.Context, deployment *store.PagesDeployment, destination string) (err error) {
	source, err := upload.OpenStoredUpload(ctx, deployment.UploadID)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	size := source.Upload.FileSize
	if size <= 0 || size > maxPagesMaxPackageSizeMB*bytesPerMiB {
		return errors.New("stored pages archive size is out of bounds")
	}
	expected := strings.TrimSpace(source.Upload.Hash)
	if expected == "" {
		expected = strings.TrimSpace(deployment.Checksum)
	}
	target, err := os.Create(destination) //nolint:gosec // destination is inside private staging
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, target.Close()) }()
	hasher := sha256.New()
	count, err := io.Copy(io.MultiWriter(target, hasher), io.LimitReader(source.Body, size+1))
	if err != nil {
		return err
	}
	if count != size || !strings.EqualFold(hex.EncodeToString(hasher.Sum(nil)), expected) {
		return errors.New("stored pages archive does not match its size or digest")
	}
	return nil
}

func writeOFPDArtifact(ctx context.Context, destination, content string) (descriptor ofpd.Descriptor, hash string, err error) {
	file, err := os.Create(destination) //nolint:gosec // destination is inside private staging
	if err != nil {
		return ofpd.Descriptor{}, "", err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	descriptor, err = ofpd.Build(ctx, file, os.DirFS(content))
	if err != nil {
		return ofpd.Descriptor{}, "", err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return ofpd.Descriptor{}, "", err
	}
	hasher := sha256.New()
	written, err := io.Copy(hasher, file)
	if err != nil {
		return ofpd.Descriptor{}, "", err
	}
	if written != descriptor.Size {
		return ofpd.Descriptor{}, "", errors.New("written OFPD size does not match its header")
	}
	return descriptor, hex.EncodeToString(hasher.Sum(nil)), nil
}

func registerOFPDArtifact(ctx context.Context, deployment *store.PagesDeployment, token, file string, descriptor ofpd.Descriptor, hash string) error {
	access := 0
	record, err := upload.IngestFromLocalPath(ctx, file, upload.IngestRequest{
		UserID:             cpidentity.GetSystemUser(ctx).ID,
		FileName:           fmt.Sprintf("pages-deployment-%d.ofpd", deployment.ID),
		Extension:          ".ofpd",
		MimeType:           ofpdMediaType,
		Hash:               hash,
		Type:               upload.ReservedPagesDeploymentType,
		AccessMode:         &access,
		SkipExtensionCheck: true,
		Policy:             upload.PolicyDedupNewRecord,
		Metadata: model.UploadMetadata{Extra: map[string]any{
			pagesIngestMarkerKey:      pagesIngestMarkerV2,
			pagesProjectIDMetadataKey: strconv.FormatUint(uint64(deployment.ProjectID), 10),
			ofpdRootOffset:            strconv.FormatInt(descriptor.RootOffset, 10),
			ofpdRootLength:            strconv.Itoa(descriptor.RootLength),
			ofpdRootHash:              hex.EncodeToString(descriptor.RootDigest[:]),
		}},
	})
	if err != nil {
		return err
	}
	attachErr := checkAndAttachOFPD(ctx, deployment, token, record.Upload, descriptor)
	if attachErr != nil && record.Created {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), ofpdCleanupTimeout)
		defer cancel()
		if err := removePagesUploadIfUnreferenced(cleanup, deployment.ProjectID, record.Upload.ID); err != nil {
			logger.WarnF(cleanup, "[Pages] compensate OFPD upload: deployment_id=%d upload_id=%d error=%v", deployment.ID, record.Upload.ID, err)
		}
	}
	return attachErr
}

func checkAndAttachOFPD(ctx context.Context, deployment *store.PagesDeployment, token string, record model.Upload, descriptor ofpd.Descriptor) error {
	root, err := upload.OpenStoredUploadRange(ctx, record, descriptor.RootOffset, int64(descriptor.RootLength))
	if err != nil {
		return fmt.Errorf("preflight OFPD range: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(root.Body, int64(descriptor.RootLength)+1))
	if err := errors.Join(readErr, root.Close()); err != nil {
		return err
	}
	if len(data) != descriptor.RootLength || sha256.Sum256(data) != descriptor.RootDigest {
		return errors.New("stored OFPD root failed verification")
	}
	now := time.Now().UTC()
	attached, err := store.AttachPagesOFPD(ctx, deployment, record.ID, token, now, now.Add(ofpdRetiredReadWindow))
	if err == nil && !attached {
		return errors.New("pages OFPD build claim expired or deployment changed")
	}
	return err
}
