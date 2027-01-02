// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupProxyRouteRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/d/proxy-routes", GetProxyRoutes)
	router.GET("/d/proxy-routes/:id", GetProxyRouteHandler)
	router.POST("/d/proxy-routes", CreateProxyRouteHandler)
	router.POST("/d/proxy-routes/:id/update", UpdateProxyRouteHandler)
	router.POST("/d/proxy-routes/:id/delete", DeleteProxyRouteHandler)
	return router
}

func doProxyRouteJSON(t *testing.T, router *gin.Engine, method, target string, payload any) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var body *bytes.Reader
	if payload == nil {
		body = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		body = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var envelope struct {
		ErrorMsg string `json:"error_msg"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	return rec, envelope.ErrorMsg
}

func TestTunnelRevisionFollowsProxyRouteMutations(t *testing.T) {
	cleanup := setupProxyRouteTestDB(t)
	defer cleanup()
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&fixtures.Tunnel{}))

	domain := createZoneDomain(t, ctx, "tunnel.example.com", nil)
	tunnelA := &fixtures.Tunnel{TunnelID: "tun-a", Name: "tunnel-a", Enabled: true}
	tunnelB := &fixtures.Tunnel{TunnelID: "tun-b", Name: "tunnel-b", Enabled: true}
	require.NoError(t, db.DB(ctx).Create(tunnelA).Error)
	require.NoError(t, db.DB(ctx).Create(tunnelB).Error)

	created, err := CreateProxyRoute(ctx, Input{
		SiteName:         "tunnel-site",
		ZoneDomainIDs:    []uint{domain.ID},
		UpstreamType:     edgeconfig.UpstreamTypeTunnel,
		TunnelID:         &tunnelA.ID,
		TunnelTargetAddr: "127.0.0.1:8080",
		Enabled:          true,
	})
	require.NoError(t, err)

	var gotA fixtures.Tunnel
	require.NoError(t, db.DB(ctx).First(&gotA, tunnelA.ID).Error)
	assert.Equal(t, int64(2), gotA.ConfigRevision)

	// Updating a route within the same tunnel must increment its revision only once.
	_, err = UpdateProxyRoute(ctx, created.ID, Input{
		SiteName:         "tunnel-site",
		ZoneDomainIDs:    []uint{domain.ID},
		UpstreamType:     edgeconfig.UpstreamTypeTunnel,
		TunnelID:         &tunnelA.ID,
		TunnelTargetAddr: "127.0.0.1:9090",
		Enabled:          true,
	})
	require.NoError(t, err)
	require.NoError(t, db.DB(ctx).First(&gotA, tunnelA.ID).Error)
	assert.Equal(t, int64(3), gotA.ConfigRevision)

	// Moving to another tunnel notifies both previous and next tunnels once each.
	_, err = UpdateProxyRoute(ctx, created.ID, Input{
		SiteName:         "tunnel-site",
		ZoneDomainIDs:    []uint{domain.ID},
		UpstreamType:     edgeconfig.UpstreamTypeTunnel,
		TunnelID:         &tunnelB.ID,
		TunnelTargetAddr: "127.0.0.1:9090",
		Enabled:          true,
	})
	require.NoError(t, err)
	require.NoError(t, db.DB(ctx).First(&gotA, tunnelA.ID).Error)
	var gotB fixtures.Tunnel
	require.NoError(t, db.DB(ctx).First(&gotB, tunnelB.ID).Error)
	assert.Equal(t, int64(4), gotA.ConfigRevision)
	assert.Equal(t, int64(2), gotB.ConfigRevision)
	require.NoError(t, DeleteProxyRoute(ctx, created.ID))
	require.NoError(t, db.DB(ctx).First(&gotB, tunnelB.ID).Error)
	assert.Equal(t, int64(3), gotB.ConfigRevision)
}

func TestProxyRouteHandlersErrorMappingAndDirectSiteClassification(t *testing.T) {
	cleanup := setupProxyRouteTestDB(t)
	defer cleanup()
	ctx := context.Background()
	router := setupProxyRouteRouter()

	domainA := createZoneDomain(t, ctx, "a.example.com", nil)
	domainB := createZoneDomain(t, ctx, "b.example.com", nil)

	rec, msg := doProxyRouteJSON(t, router, http.MethodPost, "/d/proxy-routes", Input{
		SiteName:      "site-a",
		ZoneDomainIDs: []uint{domainA.ID},
		OriginURL:     "http://origin.example.com:8080",
	})
	require.Equal(t, http.StatusOK, rec.Code)

	rec, msg = doProxyRouteJSON(t, router, http.MethodPost, "/d/proxy-routes", Input{
		SiteName:      "site-a",
		ZoneDomainIDs: []uint{domainB.ID},
		OriginURL:     "http://origin.example.com:8080",
	})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errProxyRouteSiteNameExists, msg)

	rec, msg = doProxyRouteJSON(t, router, http.MethodGet, "/d/proxy-routes/99999", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, errProxyRouteNotFound, msg)

	// Direct site typed error mapping.
	_, err := CreateDirectSite(ctx, Input{SiteName: "site-a", ZoneDomainIDs: []uint{domainB.ID}, Upstreams: []string{"http://127.0.0.1:8080"}})
	assert.ErrorIs(t, err, ErrSiteConflict)

	_, err = CreateDirectSite(ctx, Input{SiteName: "missing-domain", ZoneDomainIDs: []uint{99999}, Upstreams: []string{"http://127.0.0.1:8080"}})
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

	_, err = CreateDirectSite(ctx, Input{SiteName: "", ZoneDomainIDs: []uint{domainB.ID}, Upstreams: []string{"http://127.0.0.1:8080"}})
	assert.ErrorIs(t, err, ErrInvalidDirectSite)

	sqlDB, closeErr := db.DB(ctx).DB()
	require.NoError(t, closeErr)
	require.NoError(t, sqlDB.Close())

	rec, msg = doProxyRouteJSON(t, router, http.MethodGet, "/d/proxy-routes", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, errProxyRouteOperationFailed, msg)

	_, err = CreateDirectSite(ctx, Input{SiteName: "closed-db", ZoneDomainIDs: []uint{domainB.ID}, Upstreams: []string{"http://127.0.0.1:8080"}})
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrSiteConflict))
	assert.False(t, errors.Is(err, ErrInvalidDirectSite))
}

func TestProxyRouteSiteOIDCHandlerBinding(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	router := setupProxyRouteRouter()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "oidc.example.com"},
		DNSNames:     []string{"oidc.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	cert := fixtures.TLSCertificate{
		Name:    "oidc.example.com",
		CertPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		KeyPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})),
	}
	require.NoError(t, conn.Create(&cert).Error)
	domain := createZoneDomain(t, ctx, "oidc.example.com", &cert.ID)
	source := fixtures.AuthSource{
		Name: "sso", Type: "oidc", IsActive: true, ClientID: "app", ClientSecret: "secret",
		OpenIDDiscoveryURL: "https://issuer.example.com/.well-known/openid-configuration",
	}
	require.NoError(t, conn.Create(&source).Error)
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyServerAddress, "https://panel.example.com"))

	postRaw := func(target, raw string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, target, bytes.NewBufferString(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Single-list restricted OIDC policy.
	createBody := `{"site_name":"oidc-site","zone_domain_ids":[` + strconv.FormatUint(uint64(domain.ID), 10) + `],"origin_url":"http://127.0.0.1:8080","enabled":true,"enable_https":true,"site_oidc":{"source_id":` + strconv.FormatUint(source.ID, 10) + `,"subjects":["alice"],"emails":[]}}`
	rec := postRaw("/d/proxy-routes", createBody)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var created struct {
		Data View `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	updateURL := "/d/proxy-routes/" + strconv.FormatUint(uint64(created.Data.ID), 10) + "/update"

	// Missing required subjects/emails keys must be rejected by UnmarshalJSON.
	incomplete := `{"site_name":"oidc-site","zone_domain_ids":[` + strconv.FormatUint(uint64(domain.ID), 10) + `],"origin_url":"http://127.0.0.1:8080","enabled":true,"enable_https":true,"site_oidc":{"source_id":` + strconv.FormatUint(source.ID, 10) + `}}`
	require.Equal(t, http.StatusBadRequest, postRaw(updateURL, incomplete).Code)

	// Unrestricted all-users policy with explicit empty slices must succeed.
	allUsers := `{"site_name":"oidc-site","zone_domain_ids":[` + strconv.FormatUint(uint64(domain.ID), 10) + `],"origin_url":"http://127.0.0.1:8080","enabled":true,"enable_https":true,"site_oidc":{"source_id":` + strconv.FormatUint(source.ID, 10) + `,"subjects":[],"emails":[]}}`
	rec = postRaw(updateURL, allUsers)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Clearing OIDC with source_id:0 and empty slices must succeed.
	clearOIDC := `{"site_name":"oidc-site","zone_domain_ids":[` + strconv.FormatUint(uint64(domain.ID), 10) + `],"origin_url":"http://127.0.0.1:8080","enabled":true,"enable_https":true,"site_oidc":{"source_id":0,"subjects":[],"emails":[]}}`
	rec = postRaw(updateURL, clearOIDC)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Case-insensitive auth keys must not be silently ignored by preserveAuth detection.
	mixedCase := `{"site_name":"oidc-site","zone_domain_ids":[` + strconv.FormatUint(uint64(domain.ID), 10) + `],"origin_url":"http://127.0.0.1:8080","enabled":true,"enable_https":true,"Basic_Auth_Enabled":true,"Basic_Auth_Username":"u","Basic_Auth_Password":"p"}`
	rec = postRaw(updateURL, mixedCase)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got, err := GetProxyRoute(ctx, created.Data.ID)
	require.NoError(t, err)
	assert.True(t, got.BasicAuthEnabled)
	assert.Equal(t, "u", got.BasicAuthUsername)
}
