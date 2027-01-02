// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
	fetchresource "github.com/Rain-kl/OpenFlare/tools/fetch-resource"
	"github.com/hibiken/asynq"
)

func TestEnrichNodeASNAndReloadFromDir(t *testing.T) {
	dir := t.TempDir()
	asnsCSV := "asn,name,class,cc\nAS13335,\"Cloudflare, Inc.\",Content,US\n"
	tagsTxt := "anycast,1\n"
	asnTagsTxt := "anycast AS13335\n"
	tableJSONL := "{\"CIDR\":\"1.1.1.0/24\",\"ASN\":13335,\"Hits\":500}\n"

	if err := os.WriteFile(filepath.Join(dir, "bgptools-asns.csv"), []byte(asnsCSV), 0o600); err != nil {
		t.Fatalf("write asns: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bgptools-tags.txt"), []byte(tagsTxt), 0o600); err != nil {
		t.Fatalf("write tags: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bgptools-asn-tags.txt"), []byte(asnTagsTxt), 0o600); err != nil {
		t.Fatalf("write asn tags: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bgptools-table.jsonl"), []byte(tableJSONL), 0o600); err != nil {
		t.Fatalf("write table: %v", err)
	}

	restoreMgr := SetManagerForTest(pkgnetintel.NewManager())
	defer restoreMgr()

	if err := ReloadFromDir(context.Background(), dir); err != nil {
		t.Fatalf("ReloadFromDir failed: %v", err)
	}

	res := LookupIP("1.1.1.1")
	if res == nil || res.ASN != 13335 || res.ASNName != "Cloudflare, Inc." {
		t.Fatalf("unexpected lookup result: %+v", res)
	}

	node := &cpnode.OpenFlareNode{
		NodeID: "edge-1",
		IP:     "1.1.1.1",
	}
	if !EnrichNodeASN(node) {
		t.Fatalf("expected EnrichNodeASN to mutate node")
	}
	if node.ASN != 13335 || node.ASNOrg != "Cloudflare, Inc." {
		t.Fatalf("unexpected node ASN fields: %+v", node)
	}
	if EnrichNodeASN(node) {
		t.Fatalf("expected second EnrichNodeASN call to report no change")
	}
}

func TestSyncDatasetsFromMockServer(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	if err := db.DB(context.Background()).AutoMigrate(&fixtures.OpenFlareNode{}); err != nil {
		t.Fatalf("automigrate node table: %v", err)
	}

	restoreMgr := SetManagerForTest(pkgnetintel.NewManager())
	defer restoreMgr()

	dir := t.TempDir()
	ctx := context.Background()
	fallbackCountry := readFallbackCountryMMDB()
	if len(fallbackCountry) == 0 {
		fallbackCountry = []byte("mock-mmdb")
	}

	var tableGz bytes.Buffer
	gzw := gzip.NewWriter(&tableGz)
	_, _ = gzw.Write([]byte("{\"CIDR\":\"1.1.1.0/24\",\"ASN\":13335,\"Hits\":999}\n"))
	if err := gzw.Close(); err != nil {
		t.Fatalf("close gzip table fixture: %v", err)
	}

	var observedBGPToolsUAs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mmdb/country.mmdb", "/mmdb/city.mmdb", "/mmdb/asn.mmdb":
			_, _ = w.Write(fallbackCountry)
		case "/bgptools-asns.csv":
			http.Redirect(w, r, "/cdn/bgptools-asns.csv", http.StatusFound)
		case "/cdn/bgptools-asns.csv":
			observedBGPToolsUAs = append(observedBGPToolsUAs, r.Header.Get("User-Agent"))
			_, _ = w.Write([]byte("asn,name,class,cc\nAS13335,Cloudflare,Content,US\nAS174,Cogent,Transit,US\n"))
		case "/bgptools-tags.txt":
			observedBGPToolsUAs = append(observedBGPToolsUAs, r.Header.Get("User-Agent"))
			_, _ = w.Write([]byte("cdn,1\nempty,0\n"))
		case "/bgptools-asn-tags.txt":
			observedBGPToolsUAs = append(observedBGPToolsUAs, r.Header.Get("User-Agent"))
			_, _ = w.Write([]byte("cdn AS13335\n"))
		case "/bgptools-table.jsonl.gz":
			observedBGPToolsUAs = append(observedBGPToolsUAs, r.Header.Get("User-Agent"))
			_, _ = w.Write(tableGz.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	restoreEP := SetSyncEndpointsForTest(SyncEndpoints{
		FyralabsCountryURL:  srv.URL + "/mmdb/country.mmdb",
		FyralabsCityURL:     srv.URL + "/mmdb/city.mmdb",
		FyralabsASNURL:      srv.URL + "/mmdb/asn.mmdb",
		BGPToolsBaseURL:     srv.URL,
		CAIDASerial2BaseURL: srv.URL + "/caida/",
	})
	defer restoreEP()

	if err := settings.SaveOrUpdateBusinessSystemConfig(ctx, model.ConfigKeyNetworkQualityEnabled, "true"); err != nil {
		t.Fatalf("enable network quality config: %v", err)
	}
	if err := settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyNetIntelDataDir, dir); err != nil {
		t.Fatalf("save data dir config: %v", err)
	}
	if err := settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyNetIntelGeoIPSource, "fyralabs"); err != nil {
		t.Fatalf("save geoip source config: %v", err)
	}

	node := &cpnode.OpenFlareNode{
		NodeID:           "node-backfill-1",
		Name:             "backfill-edge",
		IP:               "1.1.1.1",
		AccessToken:      "token-backfill-1234567890",
		Status:           "online",
		NodeType:         "edge_node",
		CapabilitiesJSON: "[]",
	}
	if err := cpnode.CreateNode(ctx, node); err != nil {
		t.Fatalf("create node: %v", err)
	}

	summary, err := SyncDatasets(ctx, true)
	if err != nil {
		t.Fatalf("SyncDatasets failed: %v", err)
	}
	if summary.CAIDAEnabled {
		t.Fatalf("expected CAIDA disabled by default")
	}
	if len(summary.Errors) != 0 {
		t.Fatalf("unexpected sync errors: %+v", summary.Errors)
	}
	if summary.BackfilledNodes != 1 {
		t.Fatalf("expected 1 backfilled node, got %d", summary.BackfilledNodes)
	}
	if len(observedBGPToolsUAs) != 4 {
		t.Fatalf("expected 4 bgp.tools requests, got %d (%v)", len(observedBGPToolsUAs), observedBGPToolsUAs)
	}
	for _, ua := range observedBGPToolsUAs {
		if ua != defaultNetIntelDownloadUA {
			t.Fatalf("expected NetIntel User-Agent %q, got %q", defaultNetIntelDownloadUA, ua)
		}
	}

	updatedNode, err := cpnode.GetNodeByNodeID(ctx, "node-backfill-1")
	if err != nil {
		t.Fatalf("load backfilled node: %v", err)
	}
	if updatedNode.ASN != 13335 || updatedNode.ASNOrg != "Cloudflare" {
		t.Fatalf("unexpected backfilled node ASN: %+v", updatedNode)
	}

	if res := LookupIP("1.1.1.1"); res == nil || res.ASN != 13335 {
		t.Fatalf("expected reloaded LookupIP for 1.1.1.1 -> AS13335, got %+v", res)
	}
	if info := LookupASN(13335); info == nil || info.Name != "Cloudflare" || len(info.Tags) != 1 || info.Tags[0] != "cdn" {
		t.Fatalf("unexpected LookupASN result: %+v", info)
	}

	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatalf("expected manifest.json to exist: %v", err)
	}

	// Second run with force=false skips fresh files (including bgptools-asn-tags.txt, not UpdatedFiles)
	// and avoids reloading NetIntel when nothing on disk changed.
	genBeforeSkip := Generation()
	manifestBefore, err := os.Stat(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("stat manifest before skip: %v", err)
	}
	second, err := SyncDatasets(ctx, false)
	if err != nil {
		t.Fatalf("second SyncDatasets failed: %v", err)
	}
	if len(second.SkippedFiles) == 0 || !slices.Contains(second.SkippedFiles, "bgptools-asn-tags.txt") {
		t.Fatalf("expected bgptools-asn-tags.txt in SkippedFiles, got skipped=%v updated=%v", second.SkippedFiles, second.UpdatedFiles)
	}
	if slices.Contains(second.UpdatedFiles, "bgptools-asn-tags.txt") {
		t.Fatalf("did not expect skipped bgptools-asn-tags.txt in UpdatedFiles: %v", second.UpdatedFiles)
	}
	if Generation() != genBeforeSkip {
		t.Fatalf("expected NetIntel generation %d unchanged on all-skipped sync, got %d", genBeforeSkip, Generation())
	}
	manifestAfter, err := os.Stat(filepath.Join(dir, "manifest.json"))
	if err != nil || !manifestAfter.ModTime().Equal(manifestBefore.ModTime()) {
		t.Fatalf("expected manifest.json not to be rewritten on all-skipped sync")
	}
}

func TestSyncDatasetsPreservesExistingTagMembersOnDownloadFailureAndReportsError(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	restoreMgr := SetManagerForTest(pkgnetintel.NewManager())
	defer restoreMgr()

	dir := t.TempDir()
	ctx := context.Background()
	if err := settings.SaveOrUpdateBusinessSystemConfig(ctx, model.ConfigKeyNetworkQualityEnabled, "true"); err != nil {
		t.Fatalf("enable network quality config: %v", err)
	}
	if err := settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyNetIntelDataDir, dir); err != nil {
		t.Fatalf("save data dir: %v", err)
	}
	existingTags := filepath.Join(dir, "bgptools-asn-tags.txt")
	if err := os.WriteFile(existingTags, []byte("cdn AS13335\n"), 0o600); err != nil {
		t.Fatalf("seed tags: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bgptools-asns.csv":
			_, _ = w.Write([]byte("asn,name,class,cc\nAS13335,Cloudflare,Content,US\n"))
		case "/bgptools-tags.txt":
			_, _ = w.Write([]byte("cdn,1\n"))
		case "/bgptools-table.jsonl.gz":
			_, _ = w.Write([]byte("{\"CIDR\":\"1.1.1.0/24\",\"ASN\":13335,\"Hits\":999}\n"))
		default:
			http.Error(w, "upstream failure", http.StatusBadGateway)
		}
	}))
	defer srv.Close()

	restoreEP := SetSyncEndpointsForTest(SyncEndpoints{
		FyralabsCountryURL:  srv.URL + "/mmdb/country.mmdb",
		FyralabsCityURL:     srv.URL + "/mmdb/city.mmdb",
		FyralabsASNURL:      srv.URL + "/mmdb/asn.mmdb",
		BGPToolsBaseURL:     srv.URL,
		CAIDASerial2BaseURL: srv.URL + "/caida/",
	})
	defer restoreEP()

	summary, err := SyncDatasets(ctx, true)
	if err == nil {
		t.Fatal("expected SyncDatasets error when upstream datasets fail")
	}
	if errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("expected 502 failure to remain retryable, got SkipRetry: %v", err)
	}
	if summary == nil || summary.Errors["bgptools_asn_tags"] == "" {
		t.Fatalf("expected bgptools_asn_tags error in summary, got %+v", summary)
	}
	raw, readErr := os.ReadFile(existingTags)
	if readErr != nil || string(raw) != "cdn AS13335\n" {
		t.Fatalf("expected existing bgptools-asn-tags.txt to remain intact, got %q (%v)", string(raw), readErr)
	}
}

func TestSyncDatasetsTreatsHTTP403AsNonRetryableAndAbortsCascade(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	restoreMgr := SetManagerForTest(pkgnetintel.NewManager())
	defer restoreMgr()

	dir := t.TempDir()
	ctx := context.Background()
	if err := settings.SaveOrUpdateBusinessSystemConfig(ctx, model.ConfigKeyNetworkQualityEnabled, "true"); err != nil {
		t.Fatalf("enable network quality config: %v", err)
	}
	if err := settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyNetIntelDataDir, dir); err != nil {
		t.Fatalf("save data dir: %v", err)
	}

	var requestedBGPTools []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mmdb/country.mmdb", "/mmdb/city.mmdb", "/mmdb/asn.mmdb":
			_, _ = w.Write([]byte("mock-mmdb"))
		case "/bgptools-asns.csv", "/bgptools-tags.txt", "/bgptools-asn-tags.txt", "/bgptools-table.jsonl.gz":
			requestedBGPTools = append(requestedBGPTools, r.URL.Path)
			http.Error(w, "forbidden", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	restoreEP := SetSyncEndpointsForTest(SyncEndpoints{
		FyralabsCountryURL:  srv.URL + "/mmdb/country.mmdb",
		FyralabsCityURL:     srv.URL + "/mmdb/city.mmdb",
		FyralabsASNURL:      srv.URL + "/mmdb/asn.mmdb",
		BGPToolsBaseURL:     srv.URL,
		CAIDASerial2BaseURL: srv.URL + "/caida/",
	})
	defer restoreEP()

	summary, err := SyncDatasets(ctx, true)
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("expected HTTP 403 SyncDatasets error to match asynq.SkipRetry, got %v", err)
	}
	if summary == nil || summary.Errors["bgptools_asns"] == "" {
		t.Fatalf("expected bgptools_asns error in summary, got %+v", summary)
	}
	if !slices.Equal(requestedBGPTools, []string{"/bgptools-asns.csv"}) {
		t.Fatalf("expected bgp.tools cascade to abort after first 403, requested: %v", requestedBGPTools)
	}

	requestedBGPTools = nil
	handler := &SyncHandler{}
	_, execErr := handler.Execute(ctx, []byte(`{"force":true}`))
	if !errors.Is(execErr, asynq.SkipRetry) {
		t.Fatalf("expected SyncHandler.Execute HTTP 403 error to match asynq.SkipRetry, got %v", execErr)
	}
	if strings.Contains(execErr.Error(), asynq.SkipRetry.Error()) {
		t.Fatalf("expected task.PermanentError not to expose asynq.SkipRetry text, got %q", execErr.Error())
	}
}

func TestNetIntelSyncHandlerValidateAndExecute(t *testing.T) {
	handler := &SyncHandler{}

	normalized, err := handler.ValidatePayload(nil)
	if err != nil {
		t.Fatalf("empty ValidatePayload failed: %v", err)
	}
	var payload SyncPayload
	if err := json.Unmarshal(normalized, &payload); err != nil || payload.Force {
		t.Fatalf("unexpected normalized payload: %s (%v)", string(normalized), err)
	}

	if _, err := handler.ValidatePayload([]byte("{invalid")); err == nil {
		t.Fatalf("expected error on invalid JSON payload")
	}

	badBZ2 := filepath.Join(t.TempDir(), "bad.bz2")
	_ = os.WriteFile(badBZ2, []byte("not-bz2"), 0o600)
	if err := fetchresource.VerifyBzip2File(badBZ2); err == nil {
		t.Fatalf("expected VerifyBzip2File to fail on non-bz2 bytes")
	}
}

func TestUnloadReloadAndSyncRespectNetworkQualitySwitch(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	restoreMgr := SetManagerForTest(pkgnetintel.NewManager())
	defer restoreMgr()
	t.Cleanup(func() {
		_ = settings.InvalidateSystemConfigCache(context.Background(), model.ConfigKeyNetworkQualityEnabled)
	})

	dir := t.TempDir()
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(dir, "bgptools-asns.csv"), []byte("asn,name,class,cc\nAS13335,Cloudflare,Content,US\n"), 0o600); err != nil {
		t.Fatalf("write asns: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bgptools-table.jsonl"), []byte("{\"CIDR\":\"1.1.1.0/24\",\"ASN\":13335,\"Hits\":500}\n"), 0o600); err != nil {
		t.Fatalf("write table: %v", err)
	}
	if err := settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyNetIntelDataDir, dir); err != nil {
		t.Fatalf("save data dir: %v", err)
	}
	if err := settings.SaveOrUpdateBusinessSystemConfig(ctx, model.ConfigKeyNetworkQualityEnabled, "true"); err != nil {
		t.Fatalf("enable switch: %v", err)
	}
	if err := Reload(ctx); err != nil {
		t.Fatalf("Reload(enabled) failed: %v", err)
	}
	if got := LookupIP("1.1.1.1"); got == nil || got.ASN != 13335 {
		t.Fatalf("expected AS13335 after enabled reload, got %+v", got)
	}
	if LookupASN(13335) == nil {
		t.Fatal("expected non-nil LookupASN after enabled reload")
	}

	if err := settings.SaveOrUpdateBusinessSystemConfig(ctx, model.ConfigKeyNetworkQualityEnabled, "false"); err != nil {
		t.Fatalf("disable switch: %v", err)
	}
	if err := Reload(ctx); err != nil {
		t.Fatalf("Reload(disabled) failed: %v", err)
	}
	if got := LookupIP("1.1.1.1"); got != nil && got.ASN != 0 {
		t.Fatalf("expected ASN=0 after unload, got %+v", got)
	}
	if LookupASN(13335) != nil {
		t.Fatal("expected nil LookupASN after unload")
	}

	summary, err := SyncDatasets(ctx, false)
	if err != nil {
		t.Fatalf("SyncDatasets(disabled) returned error: %v", err)
	}
	if !summary.Skipped || summary.SkipReason != "network_quality_disabled" {
		t.Fatalf("expected skipped disabled summary, got %+v", summary)
	}
}
