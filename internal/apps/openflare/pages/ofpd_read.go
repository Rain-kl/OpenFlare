// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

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

	"github.com/Rain-kl/Wavelet/internal/apps/upload"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/ofpd"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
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
	offsetText, _ := record.Metadata.Extra[ofpdRootOffset].(string)
	lengthText, _ := record.Metadata.Extra[ofpdRootLength].(string)
	digest, _ := record.Metadata.Extra[ofpdRootHash].(string)
	offset, offsetErr := strconv.ParseInt(offsetText, 10, 64)
	length, lengthErr := strconv.Atoi(lengthText)
	if record.Type != upload.ReservedPagesDeploymentType || !isOFPDHash(record.Hash) || !isOFPDHash(digest) ||
		offsetErr != nil || lengthErr != nil || length <= 0 || length > ofpd.MaxRootSize ||
		record.FileSize <= int64(length) || offset < ofpd.HeaderSize || offset != record.FileSize-int64(length) {
		return model.Upload{}, nil, errors.New("invalid pages OFPD storage metadata")
	}
	return record, &protocol.PagesOFPDDescriptor{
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
	project, err := repository.GetPagesProjectByID(ctx, projectID)
	if errors.Is(err, gorm.ErrRecordNotFound) ||
		(err == nil && (!project.Enabled || project.OFPDDeploymentID == nil || *project.OFPDDeploymentID != deploymentID)) {
		return nil, ErrOFPDUnavailable
	}
	if err != nil {
		return nil, err
	}
	deployment, err := repository.GetPagesDeploymentByID(ctx, deploymentID)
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
	project, err := repository.GetPagesProjectByID(ctx, projectID)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !project.Enabled) {
		return PinnedPackage{}, ErrOFPDUnavailable
	}
	if err != nil {
		return PinnedPackage{}, err
	}
	deployment, err := repository.GetPagesDeploymentByID(ctx, deploymentID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return PinnedPackage{}, ErrOFPDUnavailable
	}
	if err != nil {
		return PinnedPackage{}, err
	}
	if deployment.ProjectID != project.ID || deployment.OFPDUploadID == 0 || !ofpdReadable(project, deployment) {
		return PinnedPackage{}, ErrOFPDUnavailable
	}
	record, descriptor, err := openOFPDMetadata(ctx, deployment.OFPDUploadID)
	if err != nil {
		return PinnedPackage{}, err
	}
	etag := strconv.Quote(descriptor.Hash)
	if strings.TrimSpace(validator) != etag {
		return PinnedPackage{}, ErrPackageVersionMismatch
	}
	return openPinnedPackageRange(ctx, deployment.ID, record, etag, span)
}

func ofpdReadable(project *model.PagesProject, deployment *model.PagesDeployment) bool {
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
