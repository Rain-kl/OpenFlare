// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import (
	"context"
	"errors"
	"fmt"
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
	fetchresource "github.com/Rain-kl/OpenFlare/tools/fetch-resource"
	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

const (
	defaultOpenFlareDataBaseURL = fetchresource.DefaultBaseURL
	defaultNetIntelDownloadUA   = "OpenFlare-NetIntel/1.0 (+https://github.com/Rain-kl/OpenFlare)"
	geoIPSourceFyralabs         = "fyralabs"
	geoIPSourceSapics           = "sapics"
	defaultSkipFreshWindow      = time.Hour
	maxDownloadBytes            = fetchresource.MaxDownloadBytes
	maxSmallDatasetBytes        = 32 << 20 // 32 MiB cap for directory index
	maxBackfillNodesBatch       = 500
	downloadHTTPTimeout         = 180 * time.Second
	netIntelDirPerm             = 0o750
	netIntelFilePerm            = 0o600
	caidaFreshWindow            = 12 * time.Hour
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

func isHTTPForbiddenError(err error) bool {
	return fetchresource.IsHTTPForbiddenError(err)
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

	client := fetchresource.NewHTTPClient(downloadHTTPTimeout)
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
	tableURL := base + "/bgptools-table.jsonl.gz"
	res, err := fetchresource.DownloadFile(ctx, fetchresource.DownloadRequest{
		URL:        tableURL,
		Dest:       tableDest,
		UserAgent:  defaultNetIntelDownloadUA,
		Client:     client,
		MaxBytes:   maxDownloadBytes,
		EnsureGzip: true,
		MaxAge:     defaultSkipFreshWindow,
		Force:      force,
		DirPerm:    netIntelDirPerm,
		FilePerm:   netIntelFilePerm,
	})
	if err != nil {
		state.recordError("bgptools_table", err)
		logger.WarnF(ctx, "[NetIntel] download bgptools-table.jsonl.gz failed: %v", err)
		return
	}
	if res.Skipped {
		state.summary.SkippedFiles = append(state.summary.SkippedFiles, "bgptools-table.jsonl.gz")
		return
	}
	manifest.Datasets["bgptools_table"] = pkgnetintel.ManifestEntry{
		Filename:      "bgptools-table.jsonl.gz",
		SourceURL:     tableURL,
		License:       licenseBGPTools,
		SHA256:        res.SHA256,
		SizeBytes:     res.SizeBytes,
		FetchedAtUnix: time.Now().UTC().Unix(),
	}
	state.summary.UpdatedFiles = append(state.summary.UpdatedFiles, "bgptools-table.jsonl.gz")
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
	if !force && fetchresource.IsFreshFile(dest, caidaFreshWindow) {
		state.summary.SkippedFiles = append(state.summary.SkippedFiles, "caida-as-rel2.txt.bz2")
		return
	}

	indexBytes, err := fetchresource.DownloadBytes(ctx, fetchresource.DownloadRequest{
		URL:       base,
		UserAgent: defaultNetIntelDownloadUA,
		Client:    client,
		MaxBytes:  maxSmallDatasetBytes,
	})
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
	res, dlErr := fetchresource.DownloadFile(ctx, fetchresource.DownloadRequest{
		URL:         sourceURL,
		Dest:        dest,
		UserAgent:   defaultNetIntelDownloadUA,
		Client:      client,
		MaxBytes:    maxDownloadBytes,
		VerifyBzip2: true,
		Force:       true,
		DirPerm:     netIntelDirPerm,
		FilePerm:    netIntelFilePerm,
	})
	if dlErr != nil {
		state.recordError("caida_as_rel", dlErr)
		return
	}
	manifest.Datasets["caida_as_rel"] = pkgnetintel.ManifestEntry{
		Filename:      "caida-as-rel2.txt.bz2",
		SourceURL:     sourceURL,
		License:       licenseCAIDARuntime,
		SHA256:        res.SHA256,
		SizeBytes:     res.SizeBytes,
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
	res, err := fetchresource.DownloadFile(ctx, fetchresource.DownloadRequest{
		URL:       target.url,
		Dest:      dest,
		UserAgent: defaultNetIntelDownloadUA,
		Client:    client,
		MaxBytes:  maxDownloadBytes,
		MaxAge:    defaultSkipFreshWindow,
		Force:     force,
		DirPerm:   netIntelDirPerm,
		FilePerm:  netIntelFilePerm,
	})
	if err != nil {
		state.recordError(target.key, err)
		logger.WarnF(ctx, "[NetIntel] download %s failed: %v", target.filename, err)
		return err
	}
	if res.Skipped {
		state.summary.SkippedFiles = append(state.summary.SkippedFiles, target.filename)
		return nil
	}
	manifest.Datasets[target.key] = pkgnetintel.ManifestEntry{
		Filename:      target.filename,
		SourceURL:     target.url,
		License:       target.license,
		SHA256:        res.SHA256,
		SizeBytes:     res.SizeBytes,
		FetchedAtUnix: time.Now().UTC().Unix(),
	}
	state.summary.UpdatedFiles = append(state.summary.UpdatedFiles, target.filename)
	return nil
}

func loadExistingManifestWithStatus(dir string) (*pkgnetintel.Manifest, bool) {
	loaded, existed := fetchresource.LoadManifest(dir)
	out := &pkgnetintel.Manifest{
		GeneratedAtUnix: loaded.GeneratedAtUnix,
		GeoIPSource:     loaded.GeoIPSource,
		Datasets:        make(map[string]pkgnetintel.ManifestEntry, len(loaded.Datasets)),
	}
	for k, v := range loaded.Datasets {
		out.Datasets[k] = pkgnetintel.ManifestEntry(v)
	}
	return out, existed
}

func writeManifestAtomic(dir string, manifest *pkgnetintel.Manifest) error {
	out := &fetchresource.Manifest{
		GeneratedAtUnix: manifest.GeneratedAtUnix,
		GeoIPSource:     manifest.GeoIPSource,
		Datasets:        make(map[string]fetchresource.ManifestEntry, len(manifest.Datasets)),
	}
	for k, v := range manifest.Datasets {
		out.Datasets[k] = fetchresource.ManifestEntry(v)
	}
	return fetchresource.WriteManifestAtomic(dir, out, netIntelFilePerm)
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
