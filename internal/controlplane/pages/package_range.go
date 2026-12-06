// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pages

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
)

const maxPackageRangeBytes int64 = 8 << 20

var (
	// ErrPackageVersionMismatch indicates a missing or different package validator.
	ErrPackageVersionMismatch = errors.New("pages package version does not match")
	// ErrPackageRangeInvalid indicates that the requested interval is invalid or too large.
	ErrPackageRangeInvalid = errors.New("invalid pages package byte interval")
	// ErrPackageRangeUnsupported indicates that the archive source cannot serve a range.
	ErrPackageRangeUnsupported = errors.New("pages archive source does not support random reads")
)

// PinnedPackage carries the body and response validators for a conditional read.
type PinnedPackage struct {
	DeploymentPackage
	ETag         string
	ContentRange string
}

// OpenPinnedProjectPackage resolves the active pointer once and uses that same
// upload record for the validator and body. It accepts one strong validator.
func OpenPinnedProjectPackage(ctx context.Context, readSnapshot ActiveSnapshotReader, projectID uint, ifMatch, rangeHeader string) (PinnedPackage, error) {
	deployment, err := resolveProjectActiveDeploymentForAgent(ctx, readSnapshot, projectID)
	if err != nil {
		return PinnedPackage{}, err
	}
	if err := ensureDeploymentUploadRecord(ctx, deployment); err != nil {
		return PinnedPackage{}, err
	}
	record, err := upload.GetActiveUpload(ctx, deployment.UploadID)
	if err != nil {
		return PinnedPackage{}, err
	}
	hash := strings.TrimSpace(record.Hash)
	if hash == "" {
		hash = strings.TrimSpace(deployment.Checksum)
	}
	if _, err := hex.DecodeString(hash); len(hash) != sha256.Size*2 || err != nil {
		return PinnedPackage{}, newValidationError(errPagesDeploymentHashMissing)
	}
	etag := strconv.Quote(hash)
	if strings.TrimSpace(ifMatch) != etag {
		return PinnedPackage{}, ErrPackageVersionMismatch
	}
	if rangeHeader == "" {
		pkg, err := openDeploymentPackageFromUpload(ctx, record.ID, deployment.ID)
		return PinnedPackage{DeploymentPackage: pkg, ETag: etag}, err
	}
	return openPinnedPackageRange(ctx, deployment.ID, record, etag, rangeHeader)
}

func exactPackageRange(header string, size int64) (int64, int64, bool) {
	value, hasUnit := strings.CutPrefix(header, "bytes=")
	first, last, hasEnd := strings.Cut(value, "-")
	start, firstErr := strconv.ParseUint(first, 10, 63)
	end, lastErr := strconv.ParseUint(last, 10, 63)
	if !hasUnit || !hasEnd || firstErr != nil || lastErr != nil || size <= 0 {
		return 0, 0, false
	}
	if start > end || end >= uint64(size) || end-start >= uint64(maxPackageRangeBytes) {
		return 0, 0, false
	}
	return int64(start), int64(end), true
}
