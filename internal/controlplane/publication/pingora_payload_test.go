// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"

	oftls "github.com/Rain-kl/OpenFlare/internal/apps/openflare/tls"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/waf"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSiteOIDCSnapshotPublishesOnlyEdgeSettings(t *testing.T) {
	t.Cleanup(setupConfigVersionTestDB(t))
	ctx := t.Context()
	oldPrefix := config.Config.App.APIPrefix
	config.Config.App.APIPrefix = "/custom"
	t.Cleanup(func() { config.Config.App.APIPrefix = oldPrefix })
	route := &cpsite.ProxyRoute{
		SiteName: "private", OriginURL: "https://origin.example.com", Upstreams: `["https://origin.example.com"]`,
		Enabled: true, EnableHTTPS: true, SiteAuthTTLHours: 24, SiteAuthKey: strings.Repeat("a", 64),
		SiteOIDCSourceID: 100, SiteOIDCIssuer: "https://issuer.example.com",
		SiteOIDCSubjects: `["visitor-123"]`, SiteOIDCEmails: `["private@example.com"]`,
	}
	require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
	createSnapshotZoneDomains(t, ctx, route, "app.example.com")
	_, err := buildCurrentConfigBundle(ctx)
	require.Error(t, err, "an unset controller origin must not publish an unprotected route")
	require.NoError(t, db.DB(ctx).Create(&model.SystemConfig{
		Key: model.ConfigKeyServerAddress, Value: "https://console.example.com/", Type: "system",
	}).Error)
	bundle, err := buildCurrentConfigBundle(ctx)
	require.NoError(t, err)
	var doc edgeconfig.Document
	require.NoError(t, json.Unmarshal([]byte(bundle.SnapshotJSON), &doc))
	require.Len(t, doc.Routes, 1)
	require.Equal(t, "https://console.example.com/custom/v1/site-auth", doc.Routes[0].SiteOIDCURL)
	require.Equal(t, route.SiteAuthKey, doc.Routes[0].SiteAuthKey)
	require.Equal(t, 24, doc.Routes[0].SiteAuthTTLHours)
	for _, private := range []string{"visitor-123", "private@example.com", "issuer.example.com", "site_oidc_source_id"} {
		require.NotContains(t, bundle.SnapshotJSON, private)
	}
}

func TestServerAddressChangeTriggersSnapshotRefresh(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		route := &cpsite.ProxyRoute{
			SiteName: "oidc-refresh", OriginURL: "https://origin.example.com", Upstreams: `["https://origin.example.com"]`,
			Enabled: true, EnableHTTPS: true, SiteAuthTTLHours: 24, SiteAuthKey: strings.Repeat("b", 64),
			SiteOIDCSourceID: 100, SiteOIDCIssuer: "https://issuer.example.com",
			SiteOIDCSubjects: `[]`, SiteOIDCEmails: `[]`,
		}
		require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
		createSnapshotZoneDomains(t, ctx, route, "oidc.example.com")
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyServerAddress, "https://panel-1.example.com"))
		require.NoError(t, RefreshSiteSnapshot(ctx))
		first, err := ActiveSiteRelease(ctx, "pingora")
		require.NoError(t, err)
		require.Contains(t, first.SnapshotJSON, "https://panel-1.example.com/api/v1/site-auth")

		// Updating server_address must bump source_revision and cause RefreshSiteSnapshot to recompile.
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyServerAddress, "https://panel-2.example.com:9443"))
		require.NoError(t, RefreshSiteSnapshot(ctx))
		second, err := ActiveSiteRelease(ctx, "pingora")
		require.NoError(t, err)
		require.Greater(t, second.ReleaseSequence, first.ReleaseSequence)
		require.Contains(t, second.SnapshotJSON, "https://panel-2.example.com:9443/api/v1/site-auth")
		_ = conn
	})
}

func TestRefreshSiteSnapshotCreatesAlignedPingoraPayload(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&fixtures.TLSCertificate{}))

	oldSecret := config.Config.App.SessionSecret
	config.Config.App.SessionSecret = "pingora-payload-test-secret"
	t.Cleanup(func() { config.Config.App.SessionSecret = oldSecret })

	certPEM, keyPEM := generateTestCertKeyPairForSnapshotForDomain(t, "pingora.example.com")
	certificate, err := oftls.CreateCertificate(ctx, oftls.CertificateInput{
		Name: "pingora-cert", CertPEM: certPEM, KeyPEM: keyPEM,
	})
	require.NoError(t, err)

	route := &cpsite.ProxyRoute{
		SiteName: "pingora-site", OriginURL: "http://origin.ping.example:8080",
		Upstreams: `["http://origin.ping.example:8080"]`, Enabled: true,
		EnableHTTPS: true, EnableHTTP2: true, RedirectHTTP: true,
	}
	require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
	zone := &fixtures.Zone{Domain: "ping.example.com"}
	require.NoError(t, db.DB(ctx).Create(zone).Error)
	require.NoError(t, db.DB(ctx).Create(&fixtures.ZoneDomain{
		ZoneID: zone.ID, ProxyRouteID: &route.ID, Domain: "pingora.example.com", CertID: &certificate.ID,
	}).Error)

	require.NoError(t, db.DB(ctx).Create(&model.SystemConfig{
		Key: model.ConfigKeyPoWPage, Value: `{"template":"shield","widget":"turnstile","html":"<main>{{host}}{{widget}}</main>"}`, Type: "business", Visibility: 0,
		Description: "PoW challenge page",
	}).Error)

	require.NoError(t, RefreshSiteSnapshot(ctx))
	pingoraVersion, err := ActiveSiteRelease(ctx, "pingora")
	require.NoError(t, err)
	require.Equal(t, int64(1), pingoraVersion.ReleaseSequence)
	require.NotEmpty(t, pingoraVersion.SnapshotJSON)
	assert.NotContains(t, pingoraVersion.SupportFilesJSON, "PRIVATE KEY")
	assert.NotContains(t, pingoraVersion.SupportFilesJSON, ".key")

	payloadJSON, err := edgeconfig.Encode(pingoraVersion.SnapshotJSON, pingoraVersion.SupportFilesJSON)
	require.NoError(t, err)
	assert.NotContains(t, payloadJSON, "PRIVATE KEY")
	assert.NotContains(t, payloadJSON, "key_pem")

	var payload edgeconfig.Envelope
	require.NoError(t, json.Unmarshal([]byte(payloadJSON), &payload))
	assert.Equal(t, edgeconfig.ContractVersion, payload.ContractVersion)
	assert.JSONEq(t, pingoraVersion.SnapshotJSON, string(payload.Snapshot))
	var snapshot snapshotDocument
	require.NoError(t, json.Unmarshal(payload.Snapshot, &snapshot))
	require.Len(t, snapshot.Routes, 1)
	assert.Equal(t, []string{"tls-sni-h2-v1", "policy-runtime-v1", "shared-snapshot-v1", "tls-memory-keys-v1"}, payload.RequiredCapabilities)
	assert.Equal(t, "shield", snapshot.EdgeSettings.PoWPage.Template)
	assert.Equal(t, "turnstile", snapshot.EdgeSettings.PoWPage.Widget)
	assert.Equal(t, "<main>{{host}}{{widget}}</main>", snapshot.EdgeSettings.PoWPage.HTML)
	certAsset, ok := payload.Assets.Certificates[strconv.FormatUint(uint64(certificate.ID), 10)]
	require.True(t, ok)
	assert.Equal(t, edgeconfig.CertificatePEMDigest(certPEM), certAsset.CertSHA256)

	digest := sha256.Sum256([]byte(payloadJSON))
	assert.Equal(t, hex.EncodeToString(digest[:]), pingoraVersion.PayloadChecksum)

}

func TestCacheCorruptionRetainsSignedSiteSnapshot(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	route := &cpsite.ProxyRoute{SiteName: "protected", OriginURL: "http://origin.example.com", Enabled: true}
	require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
	zone := &fixtures.Zone{Domain: "example.com"}
	require.NoError(t, conn.Create(zone).Error)
	require.NoError(t, conn.Create(&fixtures.ZoneDomain{
		ZoneID: zone.ID, ProxyRouteID: &route.ID, Domain: "protected.example.com",
	}).Error)
	// Signed access stays active with HTTP caching off, even if a later edit is corrupt.
	route.CacheAdvancedJSON = `{"signed_url":{"enabled":true,"secret":"test-only-key-for-snapshot"}}`
	updated, err := cpsite.UpdateProxyRouteRecord(ctx, route, route.SiteAuthKey)
	require.NoError(t, err)
	require.True(t, updated)
	require.NoError(t, RefreshSiteSnapshot(ctx))
	protected, err := ActiveSiteRelease(ctx, "pingora")
	require.NoError(t, err)
	require.Contains(t, protected.SnapshotJSON, `"signed_url":{"enabled":true`)
	_, err = cpsite.RecordCachePurge(ctx, protocol.CachePurgeCommand{
		RouteID: uint64(route.ID), Mode: "url", Target: "/a?sign=private", RequestID: "purge-1",
	})
	require.NoError(t, err)
	updated, err = cpsite.UpdateProxyRouteRecord(ctx, route, route.SiteAuthKey)
	require.NoError(t, err)
	require.True(t, updated)
	require.NoError(t, RefreshSiteSnapshot(ctx))
	protected, err = ActiveSiteRelease(ctx, "pingora")
	require.NoError(t, err)
	require.Contains(t, protected.SnapshotJSON, `"cache_purge_generation":1`)
	require.Contains(t, protected.SnapshotJSON, `"request_id":"purge-1"`)
	require.NotContains(t, protected.SnapshotJSON, "sign=private")
	for _, invalid := range []string{
		"", `"broken"`, `{"signed_url":`, "null", `{} {}`, `{"signed_ur":{}}`,
		`{"signed_url":null}`, `{"signed_url":{}}`, `{"signed_url":{"enabled":true}}`,
	} {
		route.CacheAdvancedJSON = invalid
		updated, err := cpsite.UpdateProxyRouteRecord(ctx, route, route.SiteAuthKey)
		require.NoError(t, err)
		require.True(t, updated)
		require.ErrorContains(t, RefreshSiteSnapshot(ctx), "invalid stored cache")
		last, err := ActiveSiteRelease(ctx, "pingora")
		require.NoError(t, err)
		require.Equal(t, protected.PayloadChecksum, last.PayloadChecksum)
	}
}

func TestWAFWhitelistHandlersAffectEdgePayload(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/whitelist", waf.ListRequestWhitelistHandler)
	router.POST("/whitelist", waf.CreateRequestWhitelistHandler)
	router.POST("/whitelist/:id/update", waf.UpdateRequestWhitelistHandler)
	router.POST("/whitelist/:id/delete", waf.DeleteRequestWhitelistHandler)
	send := func(method, url, body string, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, status, rec.Code, rec.Body.String())
		return rec.Body.Bytes()
	}
	send(http.MethodPost, "/whitelist", `{"domain":"*.example.test","path_match":"regex","path":"["}`, http.StatusBadRequest)
	send(http.MethodPost, "/whitelist", `{"domain":"*.example.test","path_match":"regex","path":"^/hooks/\\p{L}{1000}$"}`, http.StatusBadRequest)
	send(http.MethodPost, "/whitelist", `{"domain":"a.*.example.test","path_match":"prefix","path":"/public/"}`, http.StatusBadRequest)
	send(http.MethodPost, "/whitelist", `{"domain":"example.test","path_match":"exact","path":"/hooks?id=1"}`, http.StatusBadRequest)

	var created struct {
		Data cpsecurity.WAFWhitelistEntry
	}
	raw := send(http.MethodPost, "/whitelist", `{"domain":"*.Example.Test.","path_match":"exact","path":"/health"}`, http.StatusOK)
	require.NoError(t, json.Unmarshal(raw, &created))
	require.NotZero(t, created.Data.ID)
	url := "/whitelist/" + strconv.FormatUint(uint64(created.Data.ID), 10)
	send(http.MethodPost, url+"/update", `{"domain":"*.Example.Test.","path_match":"regex","path":"^/hooks/(?P<id>\\d+)$"}`, http.StatusOK)

	var listed struct {
		Data []cpsecurity.WAFWhitelistEntry
	}
	require.NoError(t, json.Unmarshal(send(http.MethodGet, "/whitelist", "", http.StatusOK), &listed))
	require.Len(t, listed.Data, 1)
	assert.Equal(t, "*.example.test", listed.Data[0].Domain)
	assert.Equal(t, `^/hooks/(?P<id>\d+)$`, listed.Data[0].Path)

	payload := func() edgeconfig.Envelope {
		t.Helper()
		bundle, err := buildCurrentConfigBundle(ctx)
		require.NoError(t, err)
		raw, err := edgeconfig.Encode(bundle.SnapshotJSON, bundle.SupportFilesJSON)
		require.NoError(t, err)
		var envelope edgeconfig.Envelope
		require.NoError(t, json.Unmarshal([]byte(raw), &envelope))
		return envelope
	}
	const capability = "waf-request-whitelist-v1"
	envelope := payload()
	assert.Contains(t, envelope.RequiredCapabilities, capability)
	var snapshot edgeconfig.Document
	require.NoError(t, json.Unmarshal(envelope.Snapshot, &snapshot))
	require.Len(t, snapshot.WAF.RequestWhitelist, 1)
	entry := snapshot.WAF.RequestWhitelist[0]
	assert.Equal(t, "*.example.test", entry.Domain)
	assert.Equal(t, "regex", entry.PathMatch)
	assert.NotContains(t, entry.Path, "?P<")
	pattern, err := regexp.Compile(entry.Path)
	require.NoError(t, err)
	assert.True(t, pattern.MatchString("/hooks/42"))
	assert.False(t, pattern.MatchString("/hooks/42/details"))

	send(http.MethodPost, url+"/delete", "", http.StatusOK)
	envelope = payload()
	assert.NotContains(t, envelope.RequiredCapabilities, capability)
	assert.NotContains(t, string(envelope.Snapshot), "request_whitelist")
}
