// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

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
	// SourceUpload identifies a directly uploaded deployment archive or Wasm binary.
	SourceUpload = "upload"
	// SourceURL identifies a remote HTTPS artifact URL.
	SourceURL = "url"
	// SourceGitHub identifies a GitHub Release asset source.
	SourceGitHub        = "github_release"
	remoteFetchTimeout  = time.Minute
	wasmBinaryMagicText = "\x00asm"
	wasmMagicByteCount  = 4
)

var githubArtifacts = githubrelease.NewClient()

// DeploymentSource describes how a Compute deployment package is acquired.
type DeploymentSource struct {
	Kind       string
	URL        string
	Repository string
	Tag        string
	Asset      string
	Filename   string
	File       io.ReaderAt
	Size       int64
}

func (source DeploymentSource) artifact(ctx context.Context) (io.ReaderAt, int64, string, error) {
	if source.Kind == SourceUpload {
		return source.File, source.Size, source.Filename, nil
	}
	fetchCtx, cancel := context.WithTimeout(ctx, remoteFetchTimeout)
	defer cancel()
	if source.Kind == SourceGitHub {
		return source.githubArtifact(fetchCtx)
	}
	data, origin, err := artifactfetch.DownloadHTTPS(fetchCtx, source.URL, computepackage.MaxPackageBytes)
	switch {
	case errors.Is(err, artifactfetch.ErrURL):
		return nil, 0, "", ErrInvalidSource
	case errors.Is(err, artifactfetch.ErrSize):
		return nil, 0, "", ErrInvalidPackage
	case err != nil:
		return nil, 0, "", ErrSourceFetch
	default:
		return bytes.NewReader(data), int64(len(data)), origin, nil
	}
}

func (source DeploymentSource) githubArtifact(ctx context.Context) (io.ReaderAt, int64, string, error) {
	selector := githubrelease.SelectorLatest
	if source.Tag != "" {
		selector = githubrelease.SelectorTag
	}
	target, err := githubArtifacts.Resolve(ctx, githubrelease.ResolveRequest{
		Repository: source.Repository,
		Selector:   selector,
		Tag:        source.Tag,
		AssetName:  source.Asset,
	})
	switch {
	case errors.Is(err, githubrelease.ErrInvalidRequest):
		return nil, 0, "", ErrInvalidSource
	case errors.Is(err, githubrelease.ErrAssetNotFound):
		return nil, 0, "", ErrSourceAsset
	case err != nil:
		return nil, 0, "", fmt.Errorf("%w: %w", ErrSourceFetch, err)
	}
	file, err := githubArtifacts.Download(ctx, githubrelease.DownloadRequest{
		Repository: source.Repository,
		Asset:      target.Asset,
		MaxBytes:   computepackage.MaxPackageBytes,
	})
	switch {
	case errors.Is(err, githubrelease.ErrAssetTooLarge), errors.Is(err, githubrelease.ErrEmptyAsset):
		return nil, 0, "", ErrInvalidPackage
	case err != nil:
		return nil, 0, "", fmt.Errorf("%w: %w", ErrSourceFetch, err)
	}
	defer func() {
		if cleanErr := file.Cleanup(); cleanErr != nil {
			logger.WarnF(ctx, "remove temporary Compute release asset: %v", cleanErr)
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
		return nil, 0, ErrInvalidPackage
	}
	var magic [wasmMagicByteCount]byte
	if _, err := src.ReadAt(magic[:], 0); err != nil {
		return nil, 0, ErrInvalidPackage
	}
	if string(magic[:]) != wasmBinaryMagicText {
		return src, size, nil
	}
	var archive bytes.Buffer
	if _, err := computepackage.Build(&archive, io.NewSectionReader(src, 0, size)); err != nil {
		return nil, 0, fmt.Errorf("%w: %w", ErrInvalidPackage, err)
	}
	return bytes.NewReader(archive.Bytes()), int64(archive.Len()), nil
}
