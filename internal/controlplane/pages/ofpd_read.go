// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pages

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages/internal/store"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/ofpd"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"gorm.io/gorm"
)

const ofpdRetiredReadWindow = 15 * time.Minute

// ErrOFPDUnavailable reports a deployment outside the current Pages read window.
var ErrOFPDUnavailable = errors.New("pages delivery artifact is unavailable")

func openOFPDMetadata(ctx context.Context, id uint64) (model.Upload, *protocol.PagesOFPDDescriptor, error) {
	record, err := upload.GetActiveUpload(ctx, id)
	if err != nil {
		return model.Upload{}, nil, err
	}
	descriptor, err := decodeOFPDDescriptor(record)
	return record, descriptor, err
}

func decodeOFPDDescriptor(record model.Upload) (*protocol.PagesOFPDDescriptor, error) {
	offsetText, _ := record.Metadata.Extra[ofpdRootOffset].(string)
	lengthText, _ := record.Metadata.Extra[ofpdRootLength].(string)
	digest, _ := record.Metadata.Extra[ofpdRootHash].(string)
	offset, offsetErr := strconv.ParseInt(offsetText, 10, 64)
	length, lengthErr := strconv.Atoi(lengthText)
	if record.Type != upload.ReservedPagesDeploymentType || !isOFPDHash(record.Hash) || !isOFPDHash(digest) ||
		offsetErr != nil || lengthErr != nil || length <= 0 || length > ofpd.MaxRootSize ||
		record.FileSize <= int64(length) || offset < ofpd.HeaderSize || offset != record.FileSize-int64(length) {
		return nil, errors.New("invalid pages OFPD storage metadata")
	}
	return &protocol.PagesOFPDDescriptor{
		Version: ofpd.Version, Hash: record.Hash, Size: record.FileSize,
		RootOffset: offset, RootLength: length, RootDigest: digest,
	}, nil
}

func isOFPDHash(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// ActiveOFPDDescriptor validates that an immutable artifact is the current Pages release.
func ActiveOFPDDescriptor(ctx context.Context, projectID, deploymentID uint) (*protocol.PagesOFPDDescriptor, error) {
	project, err := store.GetPagesProjectByID(ctx, projectID)
	if errors.Is(err, gorm.ErrRecordNotFound) ||
		(err == nil && (!project.Enabled || project.OFPDDeploymentID == nil || *project.OFPDDeploymentID != deploymentID)) {
		return nil, ErrOFPDUnavailable
	}
	if err != nil {
		return nil, err
	}
	deployment, err := store.GetPagesDeploymentByID(ctx, deploymentID)
	if errors.Is(err, gorm.ErrRecordNotFound) ||
		(err == nil && (deployment.ProjectID != projectID || deployment.OFPDUploadID == 0)) {
		return nil, ErrOFPDUnavailable
	}
	if err != nil {
		return nil, err
	}
	_, descriptor, err := openOFPDMetadata(ctx, deployment.OFPDUploadID)
	return descriptor, err
}

// OpenPinnedOFPD reads one interval from an active or recently retired deployment.
func OpenPinnedOFPD(ctx context.Context, projectID, deploymentID uint, validator, span string) (PinnedPackage, error) {
	record, _, etag, err := resolvePinnedOFPD(ctx, projectID, deploymentID, validator)
	if err != nil {
		return PinnedPackage{}, err
	}
	return openPinnedPackageRange(ctx, deploymentID, record, etag, span)
}

// PresignPinnedOFPD grants an object-store read within the artifact's read window.
func PresignPinnedOFPD(ctx context.Context, projectID, deploymentID uint, validator string) (protocol.PagesOrigin, error) {
	record, retainUntil, _, err := resolvePinnedOFPD(ctx, projectID, deploymentID, validator)
	if err != nil {
		return protocol.PagesOrigin{}, err
	}
	now := time.Now().UTC()
	ttl := time.Minute
	if retainUntil != nil {
		ttl = min(ttl, retainUntil.Sub(now).Truncate(time.Second))
	}
	if ttl <= 0 {
		return protocol.PagesOrigin{}, ErrOFPDUnavailable
	}
	url, err := upload.PresignStoredUploadRead(ctx, record, ttl)
	return protocol.PagesOrigin{URL: url, ExpiresAt: now.Add(ttl).Unix(), TTLSec: int64(ttl.Seconds())}, err
}

func resolvePinnedOFPD(ctx context.Context, projectID, deploymentID uint, validator string) (model.Upload, *time.Time, string, error) {
	access, err := store.GetReadablePagesArtifact(ctx, projectID, deploymentID, time.Now().UTC())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return model.Upload{}, nil, "", ErrOFPDUnavailable
	}
	if err != nil {
		return model.Upload{}, nil, "", err
	}
	record, descriptor, err := openOFPDMetadata(ctx, access.OFPDUploadID)
	if err != nil {
		return model.Upload{}, nil, "", err
	}
	etag := strconv.Quote(descriptor.Hash)
	if strings.TrimSpace(validator) != etag {
		return model.Upload{}, nil, "", ErrPackageVersionMismatch
	}
	if access.OFPDDeploymentID != nil && *access.OFPDDeploymentID == deploymentID {
		return record, nil, etag, nil
	}
	return record, access.OFPDRetainUntil, etag, nil
}

func ofpdReadable(project *store.PagesProject, deployment *store.PagesDeployment) bool {
	active := project.OFPDDeploymentID
	return (active != nil && *active == deployment.ID) ||
		(deployment.OFPDRetainUntil != nil && time.Now().Before(*deployment.OFPDRetainUntil))
}

func openPinnedPackageRange(ctx context.Context, deploymentID uint, record model.Upload, etag, span string) (PinnedPackage, error) {
	start, end, ok := exactPackageRange(span, record.FileSize)
	if !ok {
		return PinnedPackage{ContentRange: fmt.Sprintf("bytes */%d", record.FileSize)}, ErrPackageRangeInvalid
	}
	opened, err := upload.OpenStoredUploadRange(ctx, record, start, end-start+1)
	if errors.Is(err, upload.ErrUploadRangeUnsupported) {
		return PinnedPackage{}, ErrPackageRangeUnsupported
	}
	if err != nil {
		return PinnedPackage{}, err
	}
	return PinnedPackage{
		DeploymentPackage: deploymentPackageFromObject(opened, deploymentID),
		ETag:              etag,
		ContentRange:      fmt.Sprintf("bytes %d-%d/%d", start, end, record.FileSize),
	}, nil
}
