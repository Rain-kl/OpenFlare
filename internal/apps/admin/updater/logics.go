// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package updater

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/platform/buildinfo"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"golang.org/x/mod/semver"
	"gorm.io/gorm"
)

const (
	githubAPIBaseURL = "https://api.github.com"
	maxArchiveSize   = int64(1024 * 1024 * 1024)
	maxReleaseSize   = int64(4 * 1024 * 1024)
	repositoryParts  = 2
	windowsOS        = "windows"
	archiveFileMode  = 0o600
	stagedBinaryMode = 0o700
	restartDelay     = time.Second
)

type releaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
	State              string `json:"state"`
}

type githubRelease struct {
	TagName    string         `json:"tag_name"`
	Name       string         `json:"name"`
	Body       string         `json:"body"`
	HTMLURL    string         `json:"html_url"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Published  time.Time      `json:"published_at"`
	Assets     []releaseAsset `json:"assets"`
}

// Status describes the current build and the newest compatible upstream release.
type Status struct {
	CurrentVersion     string `json:"current_version"`
	BuildTime          string `json:"build_time"`
	LatestVersion      string `json:"latest_version"`
	UpdateAvailable    bool   `json:"update_available"`
	CanUpgrade         bool   `json:"can_upgrade"`
	Prerelease         bool   `json:"prerelease"`
	ReleaseName        string `json:"release_name"`
	ReleaseNotes       string `json:"release_notes"`
	ReleaseURL         string `json:"release_url"`
	PublishedAt        string `json:"published_at"`
	UpstreamRepository string `json:"upstream_repository"`
	AssetName          string `json:"asset_name"`
	Platform           string `json:"platform"`
}

type releaseClient interface {
	Do(req *http.Request) (*http.Response, error)
}

type manager struct {
	client    releaseClient
	mu        sync.Mutex
	upgrading bool
}

var defaultManager = &manager{
	client: &http.Client{Timeout: 10 * time.Minute},
}

func normalizeVersion(version string) string {
	version = strings.TrimSpace(version)
	if version == "" || version == "dev" {
		return ""
	}
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	if !semver.IsValid(version) {
		return ""
	}
	return version
}

func parseRepository(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", newBadRequestError(errInvalidRepository)
	}

	if !strings.Contains(raw, "://") {
		repo := strings.TrimSuffix(strings.Trim(raw, "/"), ".git")
		if len(strings.Split(repo, "/")) == repositoryParts {
			return repo, nil
		}
		return "", newBadRequestError(errInvalidRepository)
	}

	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Hostname(), "github.com") {
		return "", newBadRequestError(errInvalidRepository)
	}
	repo := strings.TrimSuffix(strings.Trim(parsed.Path, "/"), ".git")
	if len(strings.Split(repo, "/")) != repositoryParts {
		return "", newBadRequestError(errInvalidRepository)
	}
	return repo, nil
}

func archiveExtension() string {
	if runtime.GOOS == windowsOS {
		return "zip"
	}
	return "tar.gz"
}

func expectedAssetName(tag string) string {
	return fmt.Sprintf("wavelet_%s_%s_%s.%s", tag, runtime.GOOS, runtime.GOARCH, archiveExtension())
}

func expectedAssetNames(repo, tag string) []string {
	names := []string{expectedAssetName(tag)}
	if owner, repoName, ok := strings.Cut(repo, "/"); ok && owner != "" && repoName != "" && repoName != "wavelet" {
		ext := archiveExtension()
		lowerRepo := strings.ToLower(repoName)
		names = append(names,
			fmt.Sprintf("%s_%s_%s_%s.%s", repoName, tag, runtime.GOOS, runtime.GOARCH, ext),
			fmt.Sprintf("%s_%s_%s_%s.%s", lowerRepo, tag, runtime.GOOS, runtime.GOARCH, ext),
			fmt.Sprintf("%s-server_%s_%s_%s.%s", lowerRepo, tag, runtime.GOOS, runtime.GOARCH, ext),
		)
	}
	return names
}

func selectLatestRelease(repo string, releases []githubRelease) (githubRelease, releaseAsset, error) {
	var selected githubRelease
	var selectedAsset releaseAsset
	selectedVersion := ""

	for _, release := range releases {
		version := normalizeVersion(release.TagName)
		if release.Draft || version == "" {
			continue
		}
		expectedNames := expectedAssetNames(repo, release.TagName)
		for _, asset := range release.Assets {
			matched := slices.Contains(expectedNames, asset.Name)
			if !matched || asset.BrowserDownloadURL == "" || asset.State != "uploaded" {
				continue
			}
			if selectedVersion == "" || semver.Compare(version, selectedVersion) > 0 {
				selected = release
				selectedAsset = asset
				selectedVersion = version
			}
		}
	}

	if selectedVersion == "" {
		return githubRelease{}, releaseAsset{}, newBadRequestError(errNoCompatibleRelease)
	}
	return selected, selectedAsset, nil
}

func (m *manager) fetchRelease(ctx context.Context, repo string) (githubRelease, releaseAsset, error) {
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		fmt.Sprintf("%s/repos/%s/releases?per_page=30", githubAPIBaseURL, repo),
		nil,
	)
	if err != nil {
		return githubRelease{}, releaseAsset{}, newInternalError(errReleaseRequestFailed, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "OpenFlare-Updater")
	req.Header.Set("X-Github-Api-Version", "2022-11-28")

	resp, err := m.client.Do(req)
	if err != nil {
		return githubRelease{}, releaseAsset{}, newInternalError(errReleaseRequestFailed, err)
	}
	defer func() {
		// The response body is read-only; close errors cannot affect the parsed result.
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return githubRelease{}, releaseAsset{}, newInternalError(
			errReleaseRequestFailed,
			fmt.Errorf("upstream status HTTP %d", resp.StatusCode),
		)
	}

	var releases []githubRelease
	decoder := json.NewDecoder(io.LimitReader(resp.Body, maxReleaseSize))
	if err := decoder.Decode(&releases); err != nil {
		return githubRelease{}, releaseAsset{}, newInternalError(errReleaseResponseInvalid, err)
	}

	release, asset, err := selectLatestRelease(repo, releases)
	if err != nil {
		return githubRelease{}, releaseAsset{}, err
	}
	logger.InfoF(ctx, "[Updater] Selected latest compatible release: %s (Asset: %s)", release.TagName, asset.Name)
	return release, asset, nil
}

func loadRepository(ctx context.Context) (string, error) {
	cfg, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyUpdateUpstreamRepository)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", newBadRequestError(errInvalidRepository)
		}
		return "", newInternalError(errReleaseRequestFailed, err)
	}
	return parseRepository(cfg.Value)
}

func (m *manager) status(ctx context.Context) (Status, releaseAsset, error) {
	upstreamRepo, err := loadRepository(ctx)
	if err != nil {
		return Status{}, releaseAsset{}, err
	}
	release, asset, err := m.fetchRelease(ctx, upstreamRepo)
	if err != nil {
		return Status{}, releaseAsset{}, err
	}

	currentVersion := normalizeVersion(buildinfo.Version)
	latestVersion := normalizeVersion(release.TagName)
	updateAvailable := currentVersion != "" && semver.Compare(latestVersion, currentVersion) > 0

	logger.InfoF(ctx, "[Updater] Check update complete. current: %s, latest: %s, update_available: %t", buildinfo.Version, release.TagName, updateAvailable)

	return Status{
		CurrentVersion:     buildinfo.Version,
		BuildTime:          buildinfo.BuildTime,
		LatestVersion:      release.TagName,
		UpdateAvailable:    updateAvailable,
		CanUpgrade:         updateAvailable && runtime.GOOS != windowsOS,
		Prerelease:         release.Prerelease,
		ReleaseName:        release.Name,
		ReleaseNotes:       release.Body,
		ReleaseURL:         release.HTMLURL,
		PublishedAt:        release.Published.Format(time.RFC3339),
		UpstreamRepository: upstreamRepo,
		AssetName:          asset.Name,
		Platform:           runtime.GOOS + "/" + runtime.GOARCH,
	}, asset, nil
}

func downloadArchive(ctx context.Context, client releaseClient, asset releaseAsset, destination string) error {
	if asset.Size <= 0 || asset.Size > maxArchiveSize {
		return fmt.Errorf("invalid release asset size: %d", asset.Size)
	}
	logger.InfoF(ctx, "[Updater] Downloading release asset: %s", asset.Name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.BrowserDownloadURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create update download request: %w", err)
	}
	req.Header.Set("User-Agent", "OpenFlare-Updater")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to download update asset: %w", err)
	}
	defer func() {
		// The downloaded body has already been validated by size before use.
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to download update asset: HTTP %d", resp.StatusCode)
	}

	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, archiveFileMode) //nolint:gosec // destination is created inside the verified executable directory.
	if err != nil {
		return fmt.Errorf("failed to create update archive: %w", err)
	}

	written, err := io.Copy(file, io.LimitReader(resp.Body, maxArchiveSize+1))
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("failed to write update archive: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("failed to close update archive: %w", err)
	}
	if written > maxArchiveSize || written != asset.Size {
		return fmt.Errorf("update archive size mismatch: got %d, want %d", written, asset.Size)
	}
	logger.InfoF(ctx, "[Updater] Successfully downloaded release asset to %s", destination)
	return nil
}

func safeArchivePath(destination, name string) (string, error) {
	cleanName := filepath.Clean(name)
	if filepath.IsAbs(cleanName) || cleanName == "." || cleanName == ".." || strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("archive contains an invalid path: %s", name)
	}
	target := filepath.Join(destination, cleanName)
	relative, err := filepath.Rel(destination, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("archive path escapes the destination: %s", name)
	}
	return target, nil
}

func matchBinaryName(name string, candidates []string) bool {
	for _, candidate := range candidates {
		if runtime.GOOS == windowsOS {
			if strings.EqualFold(name, candidate) {
				return true
			}
		} else if name == candidate {
			return true
		}
	}
	return false
}

func getCandidateBinaryNames(executable, repo string) []string {
	names := []string{filepath.Base(executable)}

	addName := func(base string) {
		name := base
		if runtime.GOOS == windowsOS && !strings.HasSuffix(strings.ToLower(name), ".exe") {
			name += ".exe"
		}
		if slices.Contains(names, name) {
			return
		}
		names = append(names, name)
	}

	if _, repoName, ok := strings.Cut(repo, "/"); ok && repoName != "" {
		addName(repoName)
	}
	addName("wavelet")

	return names
}

func isLikelyBinary(name string, isDir bool, mode os.FileMode) bool {
	if isDir {
		return false
	}
	base := strings.ToLower(filepath.Base(name))
	for _, excl := range []string{"license", "licence", "copying", "notice", "readme", "changelog"} {
		if strings.HasPrefix(base, excl) {
			return false
		}
	}
	if runtime.GOOS == windowsOS {
		return filepath.Ext(base) == ".exe"
	}
	// On Unix, require either the executable bit set or no file extension.
	return (mode.Perm()&0o111 != 0) || (filepath.Ext(base) == "")
}

func selectBinaryCandidate(binaries, candidates []string) (string, error) {
	if len(binaries) == 1 {
		return binaries[0], nil
	}
	for _, name := range binaries {
		if matchBinaryName(filepath.Base(name), candidates) {
			return name, nil
		}
	}
	return "", newBadRequestError(errNoCompatibleAsset)
}

func writeStagedBinary(destination, targetName string, src io.Reader) (string, error) {
	target, err := safeArchivePath(destination, targetName)
	if err != nil {
		return "", err
	}
	output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, stagedBinaryMode) //nolint:gosec // target is constrained by safeArchivePath.
	if err != nil {
		return "", err
	}
	written, copyErr := io.Copy(output, io.LimitReader(src, maxArchiveSize+1))
	closeErr := output.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if written > maxArchiveSize {
		return "", errors.New("extracted executable exceeds the size limit")
	}
	return target, nil
}

func findBinaryInTarGz(archivePath string, candidates []string) (string, error) {
	file, err := os.Open(archivePath) //nolint:gosec // archivePath is created by prepareUpgrade in the executable directory.
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()

	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return "", err
	}
	defer func() { _ = gzipReader.Close() }()

	reader := tar.NewReader(gzipReader)
	var binaries []string
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if header.Typeflag == tar.TypeReg && isLikelyBinary(header.Name, false, header.FileInfo().Mode()) {
			binaries = append(binaries, header.Name)
		}
	}
	return selectBinaryCandidate(binaries, candidates)
}

func extractTarGz(ctx context.Context, archivePath, destination, targetName string, candidates []string) (string, error) {
	binaryPathInArchive, err := findBinaryInTarGz(archivePath, candidates)
	if err != nil {
		return "", err
	}

	logger.InfoF(ctx, "[Updater] Extracting tar.gz archive: %s (extracting: %s)", archivePath, binaryPathInArchive)
	file, err := os.Open(archivePath) //nolint:gosec // archivePath is created by prepareUpgrade in the executable directory.
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()

	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return "", err
	}
	defer func() { _ = gzipReader.Close() }()

	reader := tar.NewReader(gzipReader)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if header.Name != binaryPathInArchive {
			continue
		}
		target, err := writeStagedBinary(destination, targetName, reader)
		if err != nil {
			return "", err
		}
		logger.InfoF(ctx, "[Updater] Successfully extracted binary to %s", target)
		return target, nil
	}
	return "", newBadRequestError(errNoCompatibleAsset)
}

func extractZip(ctx context.Context, archivePath, destination, targetName string, candidates []string) (string, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", err
	}
	defer func() { _ = reader.Close() }()

	filesByName := make(map[string]*zip.File, len(reader.File))
	var binaries []string
	for _, file := range reader.File {
		if !file.FileInfo().IsDir() && isLikelyBinary(file.Name, false, file.FileInfo().Mode()) {
			binaries = append(binaries, file.Name)
			filesByName[file.Name] = file
		}
	}

	binaryPathInArchive, err := selectBinaryCandidate(binaries, candidates)
	if err != nil {
		return "", err
	}
	zipFile := filesByName[binaryPathInArchive]
	logger.InfoF(ctx, "[Updater] Extracting zip archive: %s (extracting: %s)", archivePath, binaryPathInArchive)

	input, err := zipFile.Open()
	if err != nil {
		return "", err
	}
	target, writeErr := writeStagedBinary(destination, targetName, input)
	closeErr := input.Close()
	if writeErr != nil {
		return "", writeErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	logger.InfoF(ctx, "[Updater] Successfully extracted binary to %s", target)
	return target, nil
}

func (m *manager) tryStartUpgrade() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upgrading {
		return false
	}
	m.upgrading = true
	return true
}

func (m *manager) finishUpgrade() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.upgrading = false
}

func (m *manager) prepareUpgrade(ctx context.Context) (string, string, error) {
	if runtime.GOOS == windowsOS {
		return "", "", newBadRequestError(errAutomaticUpgradeBlocked)
	}
	if normalizeVersion(buildinfo.Version) == "" {
		return "", "", newBadRequestError(errDevelopmentBuild)
	}
	if !m.tryStartUpgrade() {
		return "", "", newConflictError(errUpgradeAlreadyRunning)
	}

	resetUpgrade := true
	defer func() {
		if resetUpgrade {
			m.finishUpgrade()
		}
	}()

	status, asset, err := m.status(ctx)
	if err != nil {
		return "", "", err
	}
	if !status.UpdateAvailable {
		return "", "", newBadRequestError(errAlreadyUpToDate)
	}

	logger.InfoF(ctx, "[Updater] Preparing upgrade. current: %s, latest: %s", status.CurrentVersion, status.LatestVersion)

	executable, err := os.Executable()
	if err != nil {
		return "", "", newInternalError(errUpgradePrepareFailed, fmt.Errorf("locate executable: %w", err))
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return "", "", newInternalError(errUpgradePrepareFailed, fmt.Errorf("resolve executable path: %w", err))
	}

	tempDir, err := os.MkdirTemp(filepath.Dir(executable), ".wavelet-update-*")
	if err != nil {
		return "", "", newInternalError(errUpgradePrepareFailed, fmt.Errorf("create update directory: %w", err))
	}

	archivePath := filepath.Join(tempDir, asset.Name)
	if err := downloadArchive(ctx, m.client, asset, archivePath); err != nil {
		// Cleanup is best effort because the download error is the actionable failure.
		_ = os.RemoveAll(tempDir)
		return "", "", newInternalError(errUpgradePrepareFailed, err)
	}

	stagedBinary, err := extractArchiveBinary(ctx, asset.Name, archivePath, tempDir, filepath.Base(executable), status.UpstreamRepository)
	if err != nil {
		// Cleanup is best effort because the extraction error is the actionable failure.
		_ = os.RemoveAll(tempDir)
		var apiErr *apiError
		if errors.As(err, &apiErr) {
			return "", "", err
		}
		return "", "", newInternalError(errUpgradePrepareFailed, fmt.Errorf("extract update asset: %w", err))
	}

	logger.InfoF(ctx, "[Updater] Staged binary successfully prepared: %s", stagedBinary)
	resetUpgrade = false
	return executable, stagedBinary, nil
}

func extractArchiveBinary(ctx context.Context, assetName, archivePath, tempDir, targetName, upstreamRepo string) (string, error) {
	candidates := getCandidateBinaryNames(targetName, upstreamRepo)
	if strings.HasSuffix(assetName, ".zip") {
		return extractZip(ctx, archivePath, tempDir, targetName, candidates)
	}
	return extractTarGz(ctx, archivePath, tempDir, targetName, candidates)
}

func (m *manager) scheduleRestart(ctx context.Context, executable, stagedBinary string) {
	logger.InfoF(ctx, "[Updater] upgrade prepared; restarting with %s", stagedBinary)
	restartCtx := context.WithoutCancel(ctx)
	util.Go(func() {
		time.Sleep(restartDelay)
		if err := replaceAndRestart(restartCtx, executable, stagedBinary); err != nil {
			m.finishUpgrade()
			logger.ErrorF(restartCtx, "[Updater] replace and restart failed: %v", err)
		}
	})
}
