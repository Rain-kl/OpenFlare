// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import (
	"bufio"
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
	"regexp"
	"strings"
	"sync"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

const (
	defaultOpenFlareDataBaseURL = "https://github.com/Rain-kl/OpenFlare-Data/releases/latest/download"
	defaultNetIntelDownloadUA   = "OpenFlare-NetIntel/1.0 (+https://github.com/Rain-kl/OpenFlare)"
	geoIPSourceFyralabs         = "fyralabs"
	geoIPSourceSapics           = "sapics"
	defaultSkipFreshWindow      = time.Hour
	maxDownloadBytes            = 512 << 20 // 512 MiB cap per dataset file
	maxSmallDatasetBytes        = 32 << 20  // 32 MiB cap for directory index
	maxBackfillNodesBatch       = 500
	downloadHTTPTimeout         = 180 * time.Second
	maxDownloadRedirects        = 10
	netIntelDirPerm             = 0o750
	netIntelFilePerm            = 0o600
	caidaFreshWindow            = 12 * time.Hour
	streamBufferBytes           = 32 * 1024
	gzipHeaderLen               = 2
	bz2VerifyBufSize            = 512
	licenseGeoLite2             = "CC BY-SA 4.0 / MaxMind GeoLite2 EULA"
	licenseSapics               = "PDDL-1.0 (sapics/ip-location-db)"
	licenseBGPTools             = "bgp.tools (Attribution Required)"
	licenseCAIDARuntime         = "CAIDA Acceptable Use Agreement (Runtime Opt-In)"
)

var caidaRelFilePattern = regexp.MustCompile(`[0-9]{8}\.as-rel2\.txt\.bz2`)

// SyncEndpoints configures upstream download URLs for NetIntel datasets (overridable in tests).
type SyncEndpoints struct {
	FyralabsCountryURL  string
	FyralabsCityURL     string
	FyralabsASNURL      string
	SapicsCountryURL    string
	SapicsASNURL        string
	BGPToolsBaseURL     string
	CAIDASerial2BaseURL string
}

var (
	endpointsMu     sync.RWMutex
	activeEndpoints = SyncEndpoints{
		FyralabsCountryURL:  defaultOpenFlareDataBaseURL + "/GeoLite2-Country.mmdb",
		FyralabsCityURL:     defaultOpenFlareDataBaseURL + "/GeoLite2-City.mmdb",
		FyralabsASNURL:      defaultOpenFlareDataBaseURL + "/GeoLite2-ASN.mmdb",
		SapicsCountryURL:    defaultOpenFlareDataBaseURL + "/sapics-country.mmdb",
		SapicsASNURL:        defaultOpenFlareDataBaseURL + "/sapics-asn.mmdb",
		BGPToolsBaseURL:     defaultOpenFlareDataBaseURL,
		CAIDASerial2BaseURL: "https://publicdata.caida.org/datasets/as-relationships/serial-2/",
	}
)

// SetSyncEndpointsForTest overrides download URLs for unit tests and returns a cleanup callback.
func SetSyncEndpointsForTest(ep SyncEndpoints) func() {
	endpointsMu.Lock()
	previous := activeEndpoints
	activeEndpoints = ep
	endpointsMu.Unlock()
	return func() {
		endpointsMu.Lock()
		activeEndpoints = previous
		endpointsMu.Unlock()
	}
}

func currentEndpoints() SyncEndpoints {
	endpointsMu.RLock()
	ep := activeEndpoints
	endpointsMu.RUnlock()
	return ep
}

// SyncSummary summarizes one run of NetIntel database synchronization.
type SyncSummary struct {
	Skipped         bool              `json:"skipped,omitempty"`
	SkipReason      string            `json:"skip_reason,omitempty"`
	DataDir         string            `json:"data_dir"`
	GeoIPSource     string            `json:"geoip_source"`
	CAIDAEnabled    bool              `json:"caida_enabled"`
	UpdatedFiles    []string          `json:"updated_files"`
	SkippedFiles    []string          `json:"skipped_files,omitempty"`
	Errors          map[string]string `json:"errors,omitempty"`
	BackfilledNodes int               `json:"backfilled_nodes"`
	DurationMs      int64             `json:"duration_ms"`
}

type syncOptions struct {
	dataDir      string
	geoIPSource  string
	caidaEnabled bool
}

func readConfigValue(ctx context.Context, key string) string {
	cfg, err := settings.GetSystemConfigByKey(ctx, key)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[NetIntel] read config %s failed: %v", key, err)
		}
		return ""
	}
	return strings.TrimSpace(cfg.Value)
}

type httpStatusError struct {
	StatusCode int
	URL        string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("unexpected status %d from %s", e.StatusCode, e.URL)
}

func (e *httpStatusError) Is(target error) bool {
	return e != nil && e.StatusCode == http.StatusForbidden && target == asynq.SkipRetry
}

func isHTTPForbiddenError(err error) bool {
	var statusErr *httpStatusError
	return errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusForbidden
}

type syncFailureError struct {
	errorCount   int
	nonRetryable bool
}

func (e *syncFailureError) Error() string {
	if e.nonRetryable {
		return fmt.Sprintf("netintel sync completed with %d dataset error(s) (HTTP 403 forbidden; automatic retry disabled)", e.errorCount)
	}
	return fmt.Sprintf("netintel sync completed with %d dataset error(s)", e.errorCount)
}

func (e *syncFailureError) Is(target error) bool {
	return e != nil && e.nonRetryable && target == asynq.SkipRetry
}

type syncRunState struct {
	summary      *SyncSummary
	hasForbidden bool
}

func (s *syncRunState) recordError(key string, err error) {
	if err == nil {
		return
	}
	s.summary.Errors[key] = err.Error()
	if isHTTPForbiddenError(err) || errors.Is(err, asynq.SkipRetry) {
		s.hasForbidden = true
	}
}

func readSyncOptions(ctx context.Context) syncOptions {
	opts := syncOptions{
		dataDir:     defaultDataDir,
		geoIPSource: geoIPSourceFyralabs,
	}
	if v := readConfigValue(ctx, model.ConfigKeyNetIntelDataDir); v != "" {
		opts.dataDir = v
	}
	if v := strings.ToLower(readConfigValue(ctx, model.ConfigKeyNetIntelGeoIPSource)); v == geoIPSourceFyralabs || v == geoIPSourceSapics {
		opts.geoIPSource = v
	}
	if v := readConfigValue(ctx, model.ConfigKeyNetIntelCAIDAEnabled); v != "" {
		opts.caidaEnabled = strings.EqualFold(v, "true")
	}
	return opts
}

// SyncDatasets downloads updated GeoIP/ASN, bgp.tools, and optional CAIDA datasets into dataDir,
// writes manifest.json, atomically reloads the in-memory NetIntel manager, and backfills nodes missing ASN.
func SyncDatasets(ctx context.Context, force bool) (*SyncSummary, error) {
	started := time.Now()
	if !settings.IsNetworkQualityEnabled(ctx) {
		Unload(ctx)
		return &SyncSummary{
			Skipped:      true,
			SkipReason:   "network_quality_disabled",
			UpdatedFiles: []string{},
			SkippedFiles: []string{},
			DurationMs:   time.Since(started).Milliseconds(),
		}, nil
	}
	opts := readSyncOptions(ctx)
	ep := currentEndpoints()

	if err := os.MkdirAll(opts.dataDir, netIntelDirPerm); err != nil {
		return nil, fmt.Errorf("create netintel dir: %w", err)
	}

	summary := &SyncSummary{
		DataDir:      opts.dataDir,
		GeoIPSource:  opts.geoIPSource,
		CAIDAEnabled: opts.caidaEnabled,
		UpdatedFiles: []string{},
		SkippedFiles: []string{},
		Errors:       map[string]string{},
	}

	manifest, manifestExisted := loadExistingManifestWithStatus(opts.dataDir)
	prevGeoIPSource := manifest.GeoIPSource
	manifest.GeoIPSource = opts.geoIPSource
	if manifest.Datasets == nil {
		manifest.Datasets = make(map[string]pkgnetintel.ManifestEntry)
	}

	client := newNetIntelHTTPClient()
	state := &syncRunState{summary: summary}
	syncGeoIPDatasets(ctx, client, opts, ep, force, manifest, state)
	syncBGPToolsDatasets(ctx, client, opts, ep, force, manifest, state)
	if opts.caidaEnabled {
		syncCAIDADataset(ctx, client, opts, ep, force, manifest, state)
	}

	if len(summary.UpdatedFiles) > 0 || !manifestExisted || prevGeoIPSource != opts.geoIPSource {
		manifest.GeneratedAtUnix = time.Now().UTC().Unix()
		if err := writeManifestAtomic(opts.dataDir, manifest); err != nil {
			summary.Errors["manifest"] = err.Error()
			logger.WarnF(ctx, "[NetIntel] write manifest.json failed: %v", err)
		}
	}

	if err := pkgnetintel.EnsureBGPToolsIndex(opts.dataDir, manifest); err != nil {
		summary.Errors["bgptools_index"] = err.Error()
		logger.WarnF(ctx, "[NetIntel] build bgp.tools binary index failed: %v", err)
	}

	if err := Reload(ctx); err != nil {
		summary.Errors["reload"] = err.Error()
	}

	summary.BackfilledNodes = BackfillMissingNodeASNs(ctx)
	summary.DurationMs = time.Since(started).Milliseconds()
	if len(summary.Errors) == 0 {
		summary.Errors = nil
		return summary, nil
	}
	return summary, &syncFailureError{
		errorCount:   len(summary.Errors),
		nonRetryable: state.hasForbidden,
	}
}

func newNetIntelHTTPClient() *http.Client {
	return &http.Client{
		Timeout: downloadHTTPTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxDownloadRedirects {
				return errors.New("stopped after 10 redirects")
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

type datasetTarget struct {
	key      string
	filename string
	url      string
	license  string
}

func syncGeoIPDatasets(
	ctx context.Context,
	client *http.Client,
	opts syncOptions,
	ep SyncEndpoints,
	force bool,
	manifest *pkgnetintel.Manifest,
	state *syncRunState,
) {
	var targets []datasetTarget
	if opts.geoIPSource == geoIPSourceSapics {
		targets = []datasetTarget{
			{key: "geoip_country", filename: "sapics-country.mmdb", url: ep.SapicsCountryURL, license: licenseSapics},
			{key: "geoip_asn", filename: "sapics-asn.mmdb", url: ep.SapicsASNURL, license: licenseSapics},
		}
	} else {
		targets = []datasetTarget{
			{key: "geoip_country", filename: "GeoLite2-Country.mmdb", url: ep.FyralabsCountryURL, license: licenseGeoLite2},
			{key: "geoip_city", filename: "GeoLite2-City.mmdb", url: ep.FyralabsCityURL, license: licenseGeoLite2},
			{key: "geoip_asn", filename: "GeoLite2-ASN.mmdb", url: ep.FyralabsASNURL, license: licenseGeoLite2},
		}
	}
	syncDirectTargets(ctx, client, opts.dataDir, targets, force, manifest, state, "GeoIP")
}

func syncDirectTargets(
	ctx context.Context,
	client *http.Client,
	dir string,
	targets []datasetTarget,
	force bool,
	manifest *pkgnetintel.Manifest,
	state *syncRunState,
	label string,
) bool {
	for _, target := range targets {
		if err := syncDirectTarget(ctx, client, dir, target, force, manifest, state); isHTTPForbiddenError(err) {
			logger.WarnF(ctx, "[NetIntel] aborting remaining %s dataset downloads after HTTP 403", label)
			return true
		}
	}
	return false
}

func syncBGPToolsDatasets(
	ctx context.Context,
	client *http.Client,
	opts syncOptions,
	ep SyncEndpoints,
	force bool,
	manifest *pkgnetintel.Manifest,
	state *syncRunState,
) {
	base := strings.TrimRight(ep.BGPToolsBaseURL, "/")
	if base == "" {
		return
	}

	directTargets := []datasetTarget{
		{key: "bgptools_asns", filename: "bgptools-asns.csv", url: base + "/bgptools-asns.csv", license: licenseBGPTools},
		{key: "bgptools_tags", filename: "bgptools-tags.txt", url: base + "/bgptools-tags.txt", license: licenseBGPTools},
		{key: "bgptools_asn_tags", filename: "bgptools-asn-tags.txt", url: base + "/bgptools-asn-tags.txt", license: licenseBGPTools},
	}
	if syncDirectTargets(ctx, client, opts.dataDir, directTargets, force, manifest, state, "bgp.tools") {
		return
	}

	tableDest := filepath.Join(opts.dataDir, "bgptools-table.jsonl.gz")
	if !force && isFreshFile(tableDest, defaultSkipFreshWindow) {
		state.summary.SkippedFiles = append(state.summary.SkippedFiles, "bgptools-table.jsonl.gz")
		return
	}
	entry, err := downloadBGPToolsTableGzip(ctx, client, base+"/bgptools-table.jsonl.gz", tableDest)
	if err != nil {
		state.recordError("bgptools_table", err)
		logger.WarnF(ctx, "[NetIntel] download bgptools-table.jsonl.gz failed: %v", err)
		return
	}
	manifest.Datasets["bgptools_table"] = entry
	state.summary.UpdatedFiles = append(state.summary.UpdatedFiles, entry.Filename)
}

func syncCAIDADataset(
	ctx context.Context,
	client *http.Client,
	opts syncOptions,
	ep SyncEndpoints,
	force bool,
	manifest *pkgnetintel.Manifest,
	state *syncRunState,
) {
	base := strings.TrimRight(ep.CAIDASerial2BaseURL, "/") + "/"
	dest := filepath.Join(opts.dataDir, "caida-as-rel2.txt.bz2")
	if !force && isFreshFile(dest, caidaFreshWindow) {
		state.summary.SkippedFiles = append(state.summary.SkippedFiles, "caida-as-rel2.txt.bz2")
		return
	}

	indexBytes, err := downloadBytes(ctx, client, base, maxSmallDatasetBytes)
	if err != nil {
		state.recordError("caida_as_rel", err)
		logger.WarnF(ctx, "[NetIntel] fetch CAIDA index failed: %v", err)
		return
	}
	matches := caidaRelFilePattern.FindAllString(string(indexBytes), -1)
	if len(matches) == 0 {
		state.summary.Errors["caida_as_rel"] = "no serial-2 as-rel2.txt.bz2 found in CAIDA directory index"
		return
	}
	latestName := matches[0]
	for _, m := range matches[1:] {
		if m > latestName {
			latestName = m
		}
	}
	sourceURL := base + latestName
	tmpPath := dest + ".tmp"
	size, shaHex, dlErr := downloadStreamToFile(ctx, client, sourceURL, tmpPath, maxDownloadBytes)
	if dlErr != nil {
		_ = os.Remove(tmpPath)
		state.recordError("caida_as_rel", dlErr)
		return
	}
	// Verify bzip2 framing before replacing active dataset.
	if err := verifyBzip2Readable(tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		state.summary.Errors["caida_as_rel"] = fmt.Sprintf("invalid caida bzip2 archive: %v", err)
		return
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		state.summary.Errors["caida_as_rel"] = err.Error()
		return
	}
	manifest.Datasets["caida_as_rel"] = pkgnetintel.ManifestEntry{
		Filename:      "caida-as-rel2.txt.bz2",
		SourceURL:     sourceURL,
		License:       licenseCAIDARuntime,
		SHA256:        shaHex,
		SizeBytes:     size,
		FetchedAtUnix: time.Now().UTC().Unix(),
	}
	state.summary.UpdatedFiles = append(state.summary.UpdatedFiles, "caida-as-rel2.txt.bz2")
}

func syncDirectTarget(
	ctx context.Context,
	client *http.Client,
	dir string,
	target datasetTarget,
	force bool,
	manifest *pkgnetintel.Manifest,
	state *syncRunState,
) error {
	if strings.TrimSpace(target.url) == "" {
		return nil
	}
	dest := filepath.Join(dir, target.filename)
	if !force && isFreshFile(dest, defaultSkipFreshWindow) {
		state.summary.SkippedFiles = append(state.summary.SkippedFiles, target.filename)
		return nil
	}
	tmpPath := dest + ".tmp"
	size, shaHex, err := downloadStreamToFile(ctx, client, target.url, tmpPath, maxDownloadBytes)
	if err != nil {
		_ = os.Remove(tmpPath)
		state.recordError(target.key, err)
		logger.WarnF(ctx, "[NetIntel] download %s failed: %v", target.filename, err)
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		state.summary.Errors[target.key] = err.Error()
		return err
	}
	manifest.Datasets[target.key] = pkgnetintel.ManifestEntry{
		Filename:      target.filename,
		SourceURL:     target.url,
		License:       target.license,
		SHA256:        shaHex,
		SizeBytes:     size,
		FetchedAtUnix: time.Now().UTC().Unix(),
	}
	state.summary.UpdatedFiles = append(state.summary.UpdatedFiles, target.filename)
	return nil
}

func doNetIntelGet(ctx context.Context, client *http.Client, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", defaultNetIntelDownloadUA)
	resp, err := client.Do(req) //nolint:gosec // URL comes from configured NetIntel dataset endpoints
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_ = resp.Body.Close()
		return nil, &httpStatusError{
			StatusCode: resp.StatusCode,
			URL:        rawURL,
		}
	}
	return resp, nil
}

func downloadBGPToolsTableGzip(
	ctx context.Context,
	client *http.Client,
	url string,
	dest string,
) (pkgnetintel.ManifestEntry, error) {
	resp, err := doNetIntelGet(ctx, client, url)
	if err != nil {
		return pkgnetintel.ManifestEntry{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	tmpPath := dest + ".tmp"
	file, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, netIntelFilePerm) //nolint:gosec // temp file inside dataDir
	if err != nil {
		return pkgnetintel.ManifestEntry{}, err
	}
	cleanupTmp := func() {
		_ = file.Close()
		_ = os.Remove(tmpPath)
	}

	limited := io.LimitReader(resp.Body, maxDownloadBytes)
	br := bufio.NewReaderSize(limited, streamBufferBytes)
	head, peekErr := br.Peek(gzipHeaderLen)
	if peekErr != nil && peekErr != io.EOF {
		cleanupTmp()
		return pkgnetintel.ManifestEntry{}, peekErr
	}
	alreadyGzip := len(head) == gzipHeaderLen && head[0] == 0x1f && head[1] == 0x8b

	hasher := sha256.New()
	multiOut := io.MultiWriter(file, hasher)
	var written int64
	if alreadyGzip {
		written, err = io.Copy(multiOut, br)
	} else {
		gzw := gzip.NewWriter(multiOut)
		written, err = io.Copy(gzw, br)
		if closeErr := gzw.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		cleanupTmp()
		return pkgnetintel.ManifestEntry{}, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return pkgnetintel.ManifestEntry{}, err
	}
	info, statErr := os.Stat(tmpPath)
	if statErr != nil || info.Size() == 0 || written == 0 {
		_ = os.Remove(tmpPath)
		return pkgnetintel.ManifestEntry{}, fmt.Errorf("downloaded empty bgp.tools table")
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return pkgnetintel.ManifestEntry{}, err
	}
	return pkgnetintel.ManifestEntry{
		Filename:      filepath.Base(dest),
		SourceURL:     url,
		License:       licenseBGPTools,
		SHA256:        hex.EncodeToString(hasher.Sum(nil)),
		SizeBytes:     info.Size(),
		FetchedAtUnix: time.Now().UTC().Unix(),
	}, nil
}

func downloadBytes(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	resp, err := doNetIntelGet(ctx, client, url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func downloadStreamToFile(ctx context.Context, client *http.Client, url, dest string, limit int64) (int64, string, error) {
	resp, err := doNetIntelGet(ctx, client, url)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()

	file, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, netIntelFilePerm) //nolint:gosec // path is controlled temp destination
	if err != nil {
		return 0, "", err
	}
	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(file, hasher), io.LimitReader(resp.Body, limit))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, "", err
	}
	if written == 0 {
		return 0, "", fmt.Errorf("downloaded empty body from %s", url)
	}
	return written, hex.EncodeToString(hasher.Sum(nil)), nil
}

func verifyBzip2Readable(path string) error {
	file, err := os.Open(path) //nolint:gosec // temp file inside dataDir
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

func isFreshFile(path string, maxAge time.Duration) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		return false
	}
	return time.Since(info.ModTime()) < maxAge
}

func loadExistingManifestWithStatus(dir string) (*pkgnetintel.Manifest, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json")) //nolint:gosec // fixed filename under dataDir
	if err != nil {
		return &pkgnetintel.Manifest{Datasets: map[string]pkgnetintel.ManifestEntry{}}, false
	}
	var parsed pkgnetintel.Manifest
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return &pkgnetintel.Manifest{Datasets: map[string]pkgnetintel.ManifestEntry{}}, false
	}
	if parsed.Datasets == nil {
		parsed.Datasets = map[string]pkgnetintel.ManifestEntry{}
	}
	return &parsed, true
}

func writeManifestAtomic(dir string, manifest *pkgnetintel.Manifest) error {
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	dest := filepath.Join(dir, "manifest.json")
	tmpPath := dest + ".tmp"
	if err := os.WriteFile(tmpPath, encoded, netIntelFilePerm); err != nil { //nolint:gosec // temp file inside dataDir
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// BackfillMissingNodeASNs resolves ASN/ASNOrg and city-level geo metadata for nodes missing ASN
// or still relying on legacy country-centroid coordinates when geo is not manually locked.
func BackfillMissingNodeASNs(ctx context.Context) int {
	nodes, err := cpnode.ListOpenFlareNodesNeedingGeoOrASN(ctx, maxBackfillNodesBatch)
	if err != nil {
		logger.WarnF(ctx, "[NetIntel] list nodes needing ASN/geo backfill failed: %v", err)
		return 0
	}
	updated := 0
	for i := range nodes {
		node := nodes[i]
		asnChanged := EnrichNodeASN(&node)
		geoChanged := enrichNodeCityGeo(&node)
		if !asnChanged && !geoChanged {
			continue
		}
		if err := cpnode.UpdateOpenFlareNodeGeoAndASN(ctx, &node); err != nil {
			logger.WarnF(ctx, "[NetIntel] backfill node ASN/geo failed for %s: %v", node.NodeID, err)
			continue
		}
		updated++
	}
	return updated
}

func enrichNodeCityGeo(node *cpnode.OpenFlareNode) bool {
	if node == nil || node.GeoManualOverride {
		return false
	}
	ip := strings.TrimSpace(node.IP)
	if ip == "" {
		return false
	}
	res := LookupIP(ip)
	if res == nil || res.GeoSource != pkgnetintel.GeoSourceCity || res.Latitude == nil || res.Longitude == nil {
		return false
	}
	if node.GeoSource == pkgnetintel.GeoSourceCity &&
		node.GeoLatitude != nil && *node.GeoLatitude == *res.Latitude &&
		node.GeoLongitude != nil && *node.GeoLongitude == *res.Longitude {
		return false
	}
	lat := *res.Latitude
	lon := *res.Longitude
	node.GeoLatitude = &lat
	node.GeoLongitude = &lon
	node.GeoSource = pkgnetintel.GeoSourceCity
	if strings.TrimSpace(res.CityName) != "" {
		if strings.TrimSpace(res.CountryName) != "" && !strings.EqualFold(res.CityName, res.CountryName) {
			node.GeoName = strings.TrimSpace(res.CityName) + ", " + strings.TrimSpace(res.CountryName)
		} else {
			node.GeoName = strings.TrimSpace(res.CityName)
		}
	} else if strings.TrimSpace(res.CountryName) != "" {
		node.GeoName = strings.TrimSpace(res.CountryName)
	}
	return true
}
