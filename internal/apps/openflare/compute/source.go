// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package compute

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/integration/artifactfetch"
	"github.com/Rain-kl/OpenFlare/internal/integration/githubrelease"
	"github.com/Rain-kl/OpenFlare/internal/openflare/computepackage"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	sourceUpload = "upload"
	sourceURL    = "url"
	sourceGitHub = "github_release"
)

var (
	errInvalidSource = errors.New("invalidComputeSource")
	errSourceFetch   = errors.New("computeSourceFetchFailed")
	errSourceAsset   = errors.New("computeSourceAssetNotFound")
	githubArtifacts  = githubrelease.NewClient()
)

type deploymentSource struct {
	Kind       string
	URL        string
	Repository string
	Tag        string
	Asset      string
	Filename   string
	File       io.ReaderAt
	Size       int64
}

func (source deploymentSource) artifact(ctx context.Context) (io.ReaderAt, int64, string, error) {
	if source.Kind == sourceUpload {
		return source.File, source.Size, source.Filename, nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if source.Kind == sourceGitHub {
		return source.githubArtifact(ctx)
	}
	data, origin, err := artifactfetch.DownloadHTTPS(ctx, source.URL, computepackage.MaxPackageBytes)
	switch {
	case errors.Is(err, artifactfetch.ErrURL):
		return nil, 0, "", errInvalidSource
	case errors.Is(err, artifactfetch.ErrSize):
		return nil, 0, "", errInvalidPackage
	case err != nil:
		return nil, 0, "", errSourceFetch
	default:
		return bytes.NewReader(data), int64(len(data)), origin, nil
	}
}

func (source deploymentSource) githubArtifact(ctx context.Context) (io.ReaderAt, int64, string, error) {
	selector := githubrelease.SelectorLatest
	if source.Tag != "" {
		selector = githubrelease.SelectorTag
	}
	target, err := githubArtifacts.Resolve(ctx, githubrelease.ResolveRequest{
		Repository: source.Repository, Selector: selector, Tag: source.Tag, AssetName: source.Asset,
	})
	switch {
	case errors.Is(err, githubrelease.ErrInvalidRequest):
		return nil, 0, "", errInvalidSource
	case errors.Is(err, githubrelease.ErrAssetNotFound):
		return nil, 0, "", errSourceAsset
	case err != nil:
		return nil, 0, "", fmt.Errorf("%w: %w", errSourceFetch, err)
	}
	file, err := githubArtifacts.Download(ctx, githubrelease.DownloadRequest{
		Repository: source.Repository, Asset: target.Asset, MaxBytes: computepackage.MaxPackageBytes,
	})
	switch {
	case errors.Is(err, githubrelease.ErrAssetTooLarge), errors.Is(err, githubrelease.ErrEmptyAsset):
		return nil, 0, "", errInvalidPackage
	case err != nil:
		return nil, 0, "", fmt.Errorf("%w: %w", errSourceFetch, err)
	}
	defer func() {
		if err := file.Cleanup(); err != nil {
			logger.WarnF(ctx, "remove temporary Compute release asset: %v", err)
		}
	}()
	data, err := os.ReadFile(file.Path) //nolint:gosec // provider-created and size-checked temporary asset
	if err != nil {
		return nil, 0, "", fmt.Errorf("read temporary Compute release asset: %w", err)
	}
	ref := strings.TrimSpace(source.Repository) + "@" + target.Release.Tag + "/" + target.Asset.Name
	return bytes.NewReader(data), int64(len(data)), ref, nil
}

func normalizeDeploymentArtifact(src io.ReaderAt, size int64) (io.ReaderAt, int64, error) {
	if size <= 0 || size > computepackage.MaxPackageBytes {
		return nil, 0, errInvalidPackage
	}
	var magic [4]byte
	if _, err := src.ReadAt(magic[:], 0); err != nil {
		return nil, 0, errInvalidPackage
	}
	if string(magic[:]) != "\x00asm" {
		return src, size, nil
	}
	var archive bytes.Buffer
	if _, err := computepackage.Build(&archive, io.NewSectionReader(src, 0, size)); err != nil {
		return nil, 0, fmt.Errorf("%w: %w", errInvalidPackage, err)
	}
	return bytes.NewReader(archive.Bytes()), int64(archive.Len()), nil
}
