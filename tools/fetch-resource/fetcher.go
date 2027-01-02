// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package fetchresource

import (
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultBaseURL points to the latest release assets of Rain-kl/OpenFlare-Data.
	DefaultBaseURL = "https://github.com/Rain-kl/OpenFlare-Data/releases/download/latest"
	// DefaultUserAgent is sent on outbound dataset downloads unless overridden.
	DefaultUserAgent = "OpenFlare-Data-Fetcher/1.0 (+https://github.com/Rain-kl/OpenFlare)"
	// MaxDownloadBytes caps each downloaded dataset file at 512 MiB.
	MaxDownloadBytes int64 = 512 << 20
	// DefaultHTTPTimeout is the default timeout for HTTP dataset requests.
	DefaultHTTPTimeout = 300 * time.Second
	// DefaultRetries is the default retry count for transient HTTP failures.
	DefaultRetries = 2
	// DefaultRetryDelay is the default delay between transient retry attempts.
	DefaultRetryDelay = 2 * time.Second
	// DefaultDirPerm is used when creating destination directories if unspecified.
	DefaultDirPerm os.FileMode = 0o755
	// DefaultFilePerm is used when creating downloaded files if unspecified.
	DefaultFilePerm os.FileMode = 0o644

	maxDownloadRedirects = 10
	maxChecksumFileBytes = 1 << 20
	streamBufferBytes    = 32 * 1024
	gzipHeaderLen        = 2
	bz2VerifyBufSize     = 512
	mmdbMinSizeBytes     = 1024
	mmdbMetadataMaxBytes = 128 * 1024

	licenseGeoLite2 = "CC BY-SA 4.0 / MaxMind GeoLite2 EULA"
	licenseSapics   = "PDDL-1.0 (sapics/ip-location-db)"
	licenseBGPTools = "bgp.tools (Attribution Required)"
)

var mmdbMetadataMarker = []byte("\xab\xcd\xefMaxMind.com")

// AssetMeta describes a known OpenFlare-Data release asset for manifest generation.
type AssetMeta struct {
	Key         string
	License     string
	GeoIPSource string
}

var knownAssets = map[string]AssetMeta{
	"GeoLite2-Country.mmdb":   {Key: "geoip_country", License: licenseGeoLite2, GeoIPSource: "fyralabs"},
	"GeoLite2-City.mmdb":      {Key: "geoip_city", License: licenseGeoLite2, GeoIPSource: "fyralabs"},
	"GeoLite2-ASN.mmdb":       {Key: "geoip_asn", License: licenseGeoLite2, GeoIPSource: "fyralabs"},
	"sapics-country.mmdb":     {Key: "geoip_country", License: licenseSapics, GeoIPSource: "sapics"},
	"sapics-asn.mmdb":         {Key: "geoip_asn", License: licenseSapics, GeoIPSource: "sapics"},
	"bgptools-asns.csv":       {Key: "bgptools_asns", License: licenseBGPTools},
	"bgptools-tags.txt":       {Key: "bgptools_tags", License: licenseBGPTools},
	"bgptools-asn-tags.txt":   {Key: "bgptools_asn_tags", License: licenseBGPTools},
	"bgptools-table.jsonl.gz": {Key: "bgptools_table", License: licenseBGPTools},
}

// ManifestEntry mirrors a single dataset record in manifest.json.
type ManifestEntry struct {
	Filename      string `json:"filename"`
	SourceURL     string `json:"source_url"`
	License       string `json:"license"`
	SHA256        string `json:"sha256"`
	SizeBytes     int64  `json:"size_bytes"`
	FetchedAtUnix int64  `json:"fetched_at_unix"`
}

// Manifest describes downloaded dataset inventory on disk.
type Manifest struct {
	GeneratedAtUnix int64                    `json:"generated_at_unix"`
	GeoIPSource     string                   `json:"geoip_source"`
	Datasets        map[string]ManifestEntry `json:"datasets"`
}

// HTTPStatusError represents a non-2xx HTTP response returned by an upstream server.
type HTTPStatusError struct {
	StatusCode int
	Status     string
	URL        string
}

func (e *HTTPStatusError) Error() string {
	if e.Status != "" {
		return fmt.Sprintf("unexpected HTTP status %s from %s", e.Status, e.URL)
	}
	return fmt.Sprintf("unexpected status %d from %s", e.StatusCode, e.URL)
}

// IsForbidden reports whether the upstream server returned HTTP 403 Forbidden.
func (e *HTTPStatusError) IsForbidden() bool {
	return e != nil && e.StatusCode == http.StatusForbidden
}

// IsRateLimited reports whether the upstream server returned HTTP 429 Too Many Requests.
func (e *HTTPStatusError) IsRateLimited() bool {
	return e != nil && e.StatusCode == http.StatusTooManyRequests
}

// IsHTTPForbiddenError reports whether err wraps an HTTP 403 status error.
func IsHTTPForbiddenError(err error) bool {
	var statusErr *HTTPStatusError
	return errors.As(err, &statusErr) && statusErr.IsForbidden()
}

// DownloadRequest configures a single remote resource download.
type DownloadRequest struct {
	URL            string
	Dest           string
	UserAgent      string
	Client         *http.Client
	Timeout        time.Duration
	MaxBytes       int64
	Retries        int
	RetryDelay     time.Duration
	ExpectedSHA256 string
	// EnsureGzip hashes the compressed output bytes when combined with ExpectedSHA256.
	EnsureGzip     bool
	VerifyGzip     bool
	VerifyBzip2    bool
	VerifyMMDB     bool
	KeepExisting   bool
	MaxAge         time.Duration
	Force          bool
	DirPerm        os.FileMode
	FilePerm       os.FileMode
}

// DownloadResult summarizes the outcome of DownloadFile.
type DownloadResult struct {
	Path         string
	SizeBytes    int64
	SHA256       string
	Skipped      bool
	KeptExisting bool
}

// BatchOptions configures FetchAssets for downloading a preset or explicit list of assets.
type BatchOptions struct {
	BaseURL          string
	OutDir           string
	Preset           string
	GeoIPSource      string
	Assets           []string
	URLOverrides     map[string]string
	UserAgent        string
	Client           *http.Client
	Timeout          time.Duration
	MaxBytes         int64
	Retries          int
	RetryDelay       time.Duration
	VerifySHA256     bool
	VerifyMMDB       bool
	WriteManifest    bool
	KeepExisting     bool
	AbortOnForbidden bool
	MaxAge           time.Duration
	Force            bool
	DirPerm          os.FileMode
	FilePerm         os.FileMode
}

// BatchResult summarizes the outcome of FetchAssets.
type BatchResult struct {
	Updated  []DownloadResult
	Skipped  []string
	Kept     []string
	Manifest *Manifest
}

// AssetURL joins baseURL and an asset filename without introducing duplicate slashes.
func AssetURL(baseURL, asset string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	return base + "/" + strings.TrimLeft(strings.TrimSpace(asset), "/")
}

// LookupAssetMeta returns manifest metadata for a known OpenFlare-Data asset filename.
func LookupAssetMeta(name string) (AssetMeta, bool) {
	meta, ok := knownAssets[name]
	return meta, ok
}

// ValidateAssetName rejects empty names and path traversal segments.
func ValidateAssetName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return fmt.Errorf("invalid asset name: %q", name)
	}
	return nil
}

// PresetAssets expands a named preset into its ordered asset filenames.
// geoIPSource only affects "netintel" and "all" ("fyralabs" default, or "sapics").
func PresetAssets(preset, geoIPSource string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "dns-geoip":
		return []string{"GeoLite2-Country.mmdb", "GeoLite2-City.mmdb", "GeoLite2-ASN.mmdb"}, nil
	case "edge-geoip":
		return []string{"GeoLite2-Country.mmdb", "GeoLite2-City.mmdb"}, nil
	case "sapics":
		return []string{"sapics-country.mmdb", "sapics-asn.mmdb"}, nil
	case "bgptools":
		return []string{"bgptools-asns.csv", "bgptools-tags.txt", "bgptools-asn-tags.txt", "bgptools-table.jsonl.gz"}, nil
	case "netintel", "all":
		geo := []string{"GeoLite2-Country.mmdb", "GeoLite2-City.mmdb", "GeoLite2-ASN.mmdb"}
		if strings.EqualFold(strings.TrimSpace(geoIPSource), "sapics") {
			geo = []string{"sapics-country.mmdb", "sapics-asn.mmdb"}
		}
		return append(geo, "bgptools-asns.csv", "bgptools-tags.txt", "bgptools-asn-tags.txt", "bgptools-table.jsonl.gz"), nil
	case "netintel-sapics":
		return []string{
			"sapics-country.mmdb",
			"sapics-asn.mmdb",
			"bgptools-asns.csv",
			"bgptools-tags.txt",
			"bgptools-asn-tags.txt",
			"bgptools-table.jsonl.gz",
		}, nil
	default:
		return nil, fmt.Errorf("unknown preset %q (expected dns-geoip, edge-geoip, sapics, bgptools, netintel, netintel-sapics, or all)", preset)
	}
}

// NewHTTPClient creates an HTTP client that caps redirects and preserves User-Agent across redirects.
func NewHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = DefaultHTTPTimeout
	}
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxDownloadRedirects {
				return fmt.Errorf("stopped after %d redirects", maxDownloadRedirects)
			}
			if len(via) > 0 {
				if ua := via[0].Header.Get("User-Agent"); ua != "" && req.Header.Get("User-Agent") == "" {
					req.Header.Set("User-Agent", ua)
				}
			}
			return nil
		},
	}
}

// DownloadBytes fetches a remote resource into memory up to req.MaxBytes (default MaxDownloadBytes).
func DownloadBytes(ctx context.Context, req DownloadRequest) ([]byte, error) {
	if strings.TrimSpace(req.URL) == "" {
		return nil, errors.New("download URL is required")
	}
	limit := req.MaxBytes
	if limit <= 0 {
		limit = MaxDownloadBytes
	}
	resp, err := doGetWithRetry(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// FetchChecksums downloads and parses SHA256SUMS from baseURL.
func FetchChecksums(ctx context.Context, baseURL string, req DownloadRequest) (map[string]string, error) {
	req.URL = AssetURL(baseURL, "SHA256SUMS")
	if req.MaxBytes <= 0 {
		req.MaxBytes = maxChecksumFileBytes
	}
	raw, err := DownloadBytes(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("fetch SHA256SUMS: %w", err)
	}
	return ParseChecksums(raw), nil
}

// ParseChecksums parses sha256sum-formatted lines ("<hex>  [*]<filename>").
func ParseChecksums(raw []byte) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		out[name] = strings.ToLower(fields[0])
	}
	return out
}

// DownloadFile downloads a remote URL atomically to req.Dest with optional validation and retries.
func DownloadFile(ctx context.Context, req DownloadRequest) (DownloadResult, error) {
	if strings.TrimSpace(req.URL) == "" {
		return DownloadResult{}, errors.New("download URL is required")
	}
	if strings.TrimSpace(req.Dest) == "" {
		return DownloadResult{}, errors.New("destination path is required")
	}

	if !req.Force && req.MaxAge > 0 && IsFreshFile(req.Dest, req.MaxAge) {
		return DownloadResult{Path: req.Dest, Skipped: true}, nil
	}

	dirPerm := req.DirPerm
	if dirPerm == 0 {
		dirPerm = DefaultDirPerm
	}
	filePerm := req.FilePerm
	if filePerm == 0 {
		filePerm = DefaultFilePerm
	}
	limit := req.MaxBytes
	if limit <= 0 {
		limit = MaxDownloadBytes
	}

	if err := os.MkdirAll(filepath.Dir(req.Dest), dirPerm); err != nil {
		return DownloadResult{}, fmt.Errorf("create destination directory: %w", err)
	}

	res, err := downloadFileOnce(ctx, req, limit, filePerm)
	if err != nil {
		if req.KeepExisting && fileExistsNonEmpty(req.Dest) {
			return DownloadResult{Path: req.Dest, KeptExisting: true}, nil
		}
		return DownloadResult{}, err
	}
	return res, nil
}

func downloadFileOnce(ctx context.Context, req DownloadRequest, limit int64, filePerm os.FileMode) (DownloadResult, error) {
	resp, err := doGetWithRetry(ctx, req)
	if err != nil {
		return DownloadResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	tmpPath := req.Dest + ".tmp"
	file, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, filePerm) //nolint:gosec // controlled destination temp file
	if err != nil {
		return DownloadResult{}, err
	}
	cleanupTmp := func() {
		_ = file.Close()
		_ = os.Remove(tmpPath)
	}

	// Read limit+1 bytes so oversized responses fail instead of silently truncating.
	limited := io.LimitReader(resp.Body, limit+1)
	hasher := sha256.New()
	multiOut := io.MultiWriter(file, hasher)

	var written int64
	if req.EnsureGzip {
		br := bufio.NewReaderSize(limited, streamBufferBytes)
		head, peekErr := br.Peek(gzipHeaderLen)
		if peekErr != nil && peekErr != io.EOF {
			cleanupTmp()
			return DownloadResult{}, peekErr
		}
		alreadyGzip := len(head) == gzipHeaderLen && head[0] == 0x1f && head[1] == 0x8b
		if alreadyGzip {
			written, err = io.Copy(multiOut, br)
		} else {
			gzw := gzip.NewWriter(multiOut)
			written, err = io.Copy(gzw, br)
			if closeErr := gzw.Close(); err == nil {
				err = closeErr
			}
		}
	} else {
		written, err = io.Copy(multiOut, limited)
	}
	if err != nil {
		cleanupTmp()
		return DownloadResult{}, err
	}
	if written > limit {
		cleanupTmp()
		return DownloadResult{}, fmt.Errorf("download from %s exceeds max size limit of %d bytes", req.URL, limit)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return DownloadResult{}, err
	}

	info, statErr := os.Stat(tmpPath)
	if statErr != nil || info.Size() == 0 || written == 0 {
		_ = os.Remove(tmpPath)
		return DownloadResult{}, fmt.Errorf("downloaded empty body from %s", req.URL)
	}

	shaHex := hex.EncodeToString(hasher.Sum(nil))
	if expected := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256)); expected != "" && shaHex != expected {
		_ = os.Remove(tmpPath)
		return DownloadResult{}, fmt.Errorf("SHA-256 mismatch for %s (expected %s, got %s)", filepath.Base(req.Dest), expected, shaHex)
	}
	if req.VerifyGzip {
		if err := VerifyGzipFile(tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			return DownloadResult{}, fmt.Errorf("invalid gzip archive %s: %w", filepath.Base(req.Dest), err)
		}
	}
	if req.VerifyBzip2 {
		if err := VerifyBzip2File(tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			return DownloadResult{}, fmt.Errorf("invalid bzip2 archive %s: %w", filepath.Base(req.Dest), err)
		}
	}
	if req.VerifyMMDB {
		if err := VerifyMMDBFile(tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			return DownloadResult{}, fmt.Errorf("invalid MMDB file %s: %w", filepath.Base(req.Dest), err)
		}
	}

	if err := os.Chmod(tmpPath, filePerm); err != nil {
		_ = os.Remove(tmpPath)
		return DownloadResult{}, err
	}
	if err := os.Rename(tmpPath, req.Dest); err != nil {
		_ = os.Remove(tmpPath)
		return DownloadResult{}, err
	}

	return DownloadResult{
		Path:      req.Dest,
		SizeBytes: info.Size(),
		SHA256:    shaHex,
	}, nil
}

// FetchAssets downloads a preset and/or explicit list of OpenFlare-Data assets into opts.OutDir.
func FetchAssets(ctx context.Context, opts BatchOptions) (*BatchResult, error) {
	assets, err := resolveAssets(opts.Preset, opts.GeoIPSource, opts.Assets)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return nil, errors.New("output directory is required")
	}

	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	dirPerm := opts.DirPerm
	if dirPerm == 0 {
		dirPerm = DefaultDirPerm
	}
	if err := os.MkdirAll(opts.OutDir, dirPerm); err != nil {
		return nil, fmt.Errorf("create output directory: %w", err)
	}

	client := opts.Client
	if client == nil {
		client = NewHTTPClient(opts.Timeout)
	}

	var (
		checksums    map[string]string
		checksumsErr error
	)
	if opts.VerifySHA256 {
		checksums, checksumsErr = FetchChecksums(ctx, baseURL, DownloadRequest{
			Client:     client,
			UserAgent:  opts.UserAgent,
			Timeout:    opts.Timeout,
			Retries:    opts.Retries,
			RetryDelay: opts.RetryDelay,
		})
		if checksumsErr != nil {
			if !opts.KeepExisting {
				return nil, checksumsErr
			}
			// When KeepExisting is enabled (e.g., host installers), allow per-file fallback to existing files.
			checksums = nil
		}
	}

	result := &BatchResult{}
	requestedGeoIPSource := strings.ToLower(strings.TrimSpace(opts.GeoIPSource))
	var (
		manifest        *Manifest
		manifestExisted bool
		prevGeoIPSource string
	)
	if opts.WriteManifest {
		manifest, manifestExisted = LoadManifest(opts.OutDir)
		prevGeoIPSource = manifest.GeoIPSource
		if requestedGeoIPSource != "" {
			manifest.GeoIPSource = requestedGeoIPSource
		} else if manifest.GeoIPSource == "" {
			manifest.GeoIPSource = inferGeoIPSourceFromAssets(assets)
		}
	}

	nowUnix := time.Now().UTC().Unix()
	for _, asset := range assets {
		url := AssetURL(baseURL, asset)
		expected := ""
		overridden := false
		if opts.URLOverrides != nil {
			if override := strings.TrimSpace(opts.URLOverrides[asset]); override != "" {
				url = override
				overridden = true
			}
		}
		if opts.VerifySHA256 && !overridden {
			if checksums == nil {
				dest := filepath.Join(opts.OutDir, asset)
				if opts.KeepExisting && fileExistsNonEmpty(dest) {
					result.Kept = append(result.Kept, asset)
					continue
				}
				return nil, fmt.Errorf("SHA256SUMS unavailable for %s: %w", asset, checksumsErr)
			}
			var ok bool
			expected, ok = checksums[asset]
			if !ok {
				return nil, fmt.Errorf("asset %s not listed in SHA256SUMS", asset)
			}
		}

		dest := filepath.Join(opts.OutDir, asset)
		dlRes, dlErr := DownloadFile(ctx, DownloadRequest{
			URL:            url,
			Dest:           dest,
			UserAgent:      opts.UserAgent,
			Client:         client,
			Timeout:        opts.Timeout,
			MaxBytes:       opts.MaxBytes,
			Retries:        opts.Retries,
			RetryDelay:     opts.RetryDelay,
			ExpectedSHA256: expected,
			VerifyGzip:     strings.HasSuffix(asset, ".gz"),
			VerifyMMDB:     opts.VerifyMMDB && strings.HasSuffix(asset, ".mmdb"),
			KeepExisting:   opts.KeepExisting,
			MaxAge:         opts.MaxAge,
			Force:          opts.Force,
			DirPerm:        dirPerm,
			FilePerm:       opts.FilePerm,
		})
		if dlErr != nil {
			if opts.AbortOnForbidden && IsHTTPForbiddenError(dlErr) {
				return result, dlErr
			}
			return result, dlErr
		}
		switch {
		case dlRes.Skipped:
			result.Skipped = append(result.Skipped, asset)
		case dlRes.KeptExisting:
			result.Kept = append(result.Kept, asset)
		default:
			result.Updated = append(result.Updated, dlRes)
			if manifest != nil {
				if meta, ok := LookupAssetMeta(asset); ok {
					manifest.Datasets[meta.Key] = ManifestEntry{
						Filename:      asset,
						SourceURL:     url,
						License:       meta.License,
						SHA256:        dlRes.SHA256,
						SizeBytes:     dlRes.SizeBytes,
						FetchedAtUnix: nowUnix,
					}
					if requestedGeoIPSource == "" && meta.GeoIPSource != "" {
						manifest.GeoIPSource = meta.GeoIPSource
					}
				}
			}
		}
	}

	if manifest != nil {
		if manifest.GeoIPSource == "" {
			manifest.GeoIPSource = "fyralabs"
		}
		if len(result.Updated) > 0 || !manifestExisted || manifest.GeoIPSource != prevGeoIPSource {
			manifest.GeneratedAtUnix = nowUnix
			filePerm := opts.FilePerm
			if filePerm == 0 {
				filePerm = DefaultFilePerm
			}
			if err := WriteManifestAtomic(opts.OutDir, manifest, filePerm); err != nil {
				return result, err
			}
		}
		result.Manifest = manifest
	}

	return result, nil
}

func inferGeoIPSourceFromAssets(assets []string) string {
	for _, asset := range assets {
		if meta, ok := LookupAssetMeta(asset); ok && meta.GeoIPSource != "" {
			return meta.GeoIPSource
		}
	}
	return ""
}

func resolveAssets(preset, geoIPSource string, extra []string) ([]string, error) {
	seen := make(map[string]struct{})
	var out []string
	add := func(name string) error {
		name = strings.TrimSpace(name)
		if err := ValidateAssetName(name); err != nil {
			return err
		}
		if _, ok := seen[name]; ok {
			return nil
		}
		seen[name] = struct{}{}
		out = append(out, name)
		return nil
	}

	if strings.TrimSpace(preset) != "" {
		list, err := PresetAssets(preset, geoIPSource)
		if err != nil {
			return nil, err
		}
		for _, name := range list {
			if err := add(name); err != nil {
				return nil, err
			}
		}
	}
	for _, name := range extra {
		if err := add(name); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no assets requested; specify --preset or asset filenames")
	}
	return out, nil
}

func doGetWithRetry(ctx context.Context, req DownloadRequest) (*http.Response, error) {
	client := req.Client
	if client == nil {
		client = NewHTTPClient(req.Timeout)
	}
	ua := strings.TrimSpace(req.UserAgent)
	if ua == "" {
		ua = DefaultUserAgent
	}
	retries := req.Retries
	if retries < 0 {
		retries = 0
	}
	retryDelay := req.RetryDelay
	if retryDelay <= 0 {
		retryDelay = DefaultRetryDelay
	}

	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(retryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("User-Agent", ua)

		resp, err := client.Do(httpReq) //nolint:gosec // URL is explicitly provided by caller configuration
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
			return resp, nil
		}
		_ = resp.Body.Close()
		statusErr := &HTTPStatusError{
			StatusCode: resp.StatusCode,
			Status:     resp.Status,
			URL:        req.URL,
		}
		if statusErr.StatusCode >= http.StatusBadRequest &&
			statusErr.StatusCode < http.StatusInternalServerError &&
			statusErr.StatusCode != http.StatusRequestTimeout {
			return nil, statusErr
		}
		lastErr = statusErr
	}
	return nil, lastErr
}

// IsFreshFile reports whether path exists, is non-empty, and was modified within maxAge.
func IsFreshFile(path string, maxAge time.Duration) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		return false
	}
	return time.Since(info.ModTime()) < maxAge
}

func fileExistsNonEmpty(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

// VerifyGzipFile validates that path is a readable, well-formed gzip archive.
func VerifyGzipFile(path string) error {
	file, err := os.Open(path) //nolint:gosec // caller-supplied path
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	gzr, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, gzr); err != nil {
		_ = gzr.Close()
		return err
	}
	return gzr.Close()
}

// VerifyBzip2File validates that path begins with a readable bzip2 stream.
func VerifyBzip2File(path string) error {
	file, err := os.Open(path) //nolint:gosec // caller-supplied path
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	buf := make([]byte, bz2VerifyBufSize)
	_, err = bzip2.NewReader(file).Read(buf)
	if err == io.EOF {
		return nil
	}
	return err
}

// VerifyMMDBFile validates minimum size and presence of the MaxMind metadata marker in the trailing 128 KiB.
func VerifyMMDBFile(path string) error {
	file, err := os.Open(path) //nolint:gosec // caller-supplied path
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() < mmdbMinSizeBytes {
		return fmt.Errorf("file size %d is smaller than %d bytes", info.Size(), mmdbMinSizeBytes)
	}
	tailSize := info.Size()
	if tailSize > mmdbMetadataMaxBytes {
		tailSize = mmdbMetadataMaxBytes
		if _, err := file.Seek(info.Size()-tailSize, io.SeekStart); err != nil {
			return err
		}
	}
	tail := make([]byte, tailSize)
	if _, err := io.ReadFull(file, tail); err != nil {
		return err
	}
	if !bytes.Contains(tail, mmdbMetadataMarker) {
		return errors.New("missing MaxMind MMDB metadata marker")
	}
	return nil
}

// LoadManifest reads manifest.json from dir, reporting whether a valid manifest existed.
func LoadManifest(dir string) (*Manifest, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json")) //nolint:gosec // fixed filename under dir
	if err != nil {
		return &Manifest{Datasets: map[string]ManifestEntry{}}, false
	}
	var parsed Manifest
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return &Manifest{Datasets: map[string]ManifestEntry{}}, false
	}
	if parsed.Datasets == nil {
		parsed.Datasets = map[string]ManifestEntry{}
	}
	return &parsed, true
}

// WriteManifestAtomic serializes manifest to dir/manifest.json via temp file + rename.
func WriteManifestAtomic(dir string, manifest *Manifest, perm os.FileMode) error {
	if perm == 0 {
		perm = DefaultFilePerm
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	dest := filepath.Join(dir, "manifest.json")
	tmpPath := dest + ".tmp"
	if err := os.WriteFile(tmpPath, encoded, perm); err != nil { //nolint:gosec // temp file inside dir
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
