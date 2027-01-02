// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tls

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dnsaccount "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account"

	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTLSRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/d/tls-certificates", GetCertificates)
	router.GET("/d/tls-certificates/:id", GetCertificateDetail)
	router.POST("/d/tls-certificates", CreateCertificateHandler)
	router.POST("/d/tls-certificates/:id/update", UpdateCertificateHandler)
	router.POST("/d/tls-certificates/:id/delete", DeleteCertificateHandler)
	router.POST("/d/tls-certificates/import-file", ImportCertificateFile)
	router.POST("/d/tls-certificates/:id/update-acme", UpdateACMECertificateHandler)
	router.POST("/d/tls-certificates/:id/auto-renew", UpdateCertificateAutoRenewHandler)
	router.POST("/d/tls-certificates/:id/convert-acme", ConvertCertificateToACMEHandler)
	router.POST("/d/tls-certificates/:id/renew", RenewCertificateHandler)
	router.POST("/d/tls-certificates/:id/rotate-revoke", RotateCompromisedCertificateHandler)
	router.GET("/d/dns-accounts", GetDNSAccounts)
	router.GET("/d/dns-accounts/:id/domains", ListDNSAccountDomainsHandler)
	router.POST("/d/dns-accounts", CreateDNSAccountHandler)
	router.POST("/d/dns-accounts/:id/update", UpdateDNSAccountHandler)
	router.POST("/d/dns-accounts/:id/delete", DeleteDNSAccountHandler)
	return router
}

func doTLSJSON(t *testing.T, router *gin.Engine, method, target string, payload any) (*httptest.ResponseRecorder, string) {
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

func TestTLSCertificateHandlersErrorClassificationAndAsyncConvert(t *testing.T) {
	cleanup := setupTLSTestDB(t)
	defer cleanup()
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&fixtures.CFPointingMember{}))
	router := setupTLSRouter()

	certPEM, keyPEM := generateTestCertificatePair(t, []string{"edge.example.com"})

	// Missing content -> 400.
	rec, msg := doTLSJSON(t, router, http.MethodPost, "/d/tls-certificates", CertificateInput{Name: "empty"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, errCertificateContentRequired, msg)

	// Missing multipart files -> 400.
	rec, _ = doTLSJSON(t, router, http.MethodPost, "/d/tls-certificates/import-file", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Create valid uploaded cert -> 200; duplicate name -> 409.
	rec, _ = doTLSJSON(t, router, http.MethodPost, "/d/tls-certificates", CertificateInput{
		Name: "primary-cert", CertPEM: certPEM, KeyPEM: keyPEM,
	})
	require.Equal(t, http.StatusOK, rec.Code)

	rec, msg = doTLSJSON(t, router, http.MethodPost, "/d/tls-certificates", CertificateInput{
		Name: "primary-cert", CertPEM: certPEM, KeyPEM: keyPEM,
	})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errCertificateNameExists, msg)

	stored, err := CreateCertificate(ctx, CertificateInput{Name: "secondary-cert", CertPEM: certPEM, KeyPEM: keyPEM})
	require.NoError(t, err)

	// Uploaded cert rejected for ACME-only mutations -> 409 Conflict.
	rec, msg = doTLSJSON(t, router, http.MethodPost, fmt.Sprintf("/d/tls-certificates/%d/update-acme", stored.ID), ApplyInput{Name: "secondary-cert"})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errCertificateOnlyACME, msg)

	rec, msg = doTLSJSON(t, router, http.MethodPost, fmt.Sprintf("/d/tls-certificates/%d/auto-renew", stored.ID), AutoRenewInput{AutoRenew: false})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errCertificateOnlyACME, msg)

	rec, msg = doTLSJSON(t, router, http.MethodPost, "/d/tls-certificates/99999/auto-renew", AutoRenewInput{AutoRenew: false})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, errTLSCertNotFound, msg)

	acmeCert := &cpcert.TLSCertificate{
		Name: "acme-auto-renew", Provider: tlsProviderACME, PrimaryDomain: "auto.example.com",
		CertPEM: certPEM, KeyPEM: keyPEM, AutoRenew: true, ApplyStatus: tlsApplyStatusReady,
	}
	require.NoError(t, cpcert.CreateCertificate(ctx, acmeCert))
	obtainCalled := false
	restoreObtainGuard := SetObtainCertificateFuncForTest(func(_ context.Context, _ *cpcert.TLSCertificate) error {
		obtainCalled = true
		return nil
	})
	rec, _ = doTLSJSON(t, router, http.MethodPost, fmt.Sprintf("/d/tls-certificates/%d/auto-renew", acmeCert.ID), AutoRenewInput{AutoRenew: false})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.False(t, obtainCalled)
	reloadedAcme, err := cpcert.GetCertificateByID(ctx, acmeCert.ID)
	require.NoError(t, err)
	assert.False(t, reloadedAcme.AutoRenew)
	assert.Equal(t, tlsApplyStatusReady, reloadedAcme.ApplyStatus)

	reloadedAcme.ApplyStatus = tlsApplyStatusApplying
	require.NoError(t, cpcert.SaveCertificate(ctx, reloadedAcme))
	rec, msg = doTLSJSON(t, router, http.MethodPost, fmt.Sprintf("/d/tls-certificates/%d/auto-renew", acmeCert.ID), AutoRenewInput{AutoRenew: true})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errCertificateAlreadyApplying, msg)
	restoreObtainGuard()

	rec, msg = doTLSJSON(t, router, http.MethodPost, fmt.Sprintf("/d/tls-certificates/%d/renew", stored.ID), nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errCertificateOnlyACMERenew, msg)

	// Not found -> 404.
	rec, msg = doTLSJSON(t, router, http.MethodGet, "/d/tls-certificates/99999", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, errTLSCertNotFound, msg)

	// Async ConvertCertificateToACME transitions provider and ready status via afterSuccess hook.
	convertedDone := make(chan struct{})
	restoreObtain := SetObtainCertificateFuncForTest(func(_ context.Context, _ *cpcert.TLSCertificate) error {
		close(convertedDone)
		return nil
	})
	defer restoreObtain()

	rec, _ = doTLSJSON(t, router, http.MethodPost, fmt.Sprintf("/d/tls-certificates/%d/convert-acme", stored.ID), ApplyInput{
		Name: "secondary-cert", PrimaryDomain: "edge.example.com",
	})
	require.Equal(t, http.StatusOK, rec.Code)
	select {
	case <-convertedDone:
	case <-time.After(2 * time.Second):
		t.Fatal("async convert-acme did not invoke obtainTLSCertificate")
	}
	require.Eventually(t, func() bool {
		latest, getErr := cpcert.GetCertificateByID(ctx, stored.ID)
		return getErr == nil && latest.Provider == tlsProviderACME && latest.ApplyStatus == tlsApplyStatusReady
	}, 2*time.Second, 20*time.Millisecond)

	// Closed DB sanitizes error output to static 500 message.
	sqlDB, err := db.DB(ctx).DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	rec, msg = doTLSJSON(t, router, http.MethodGet, "/d/tls-certificates", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, errTLSOperationFailed, msg)
}

func TestDNSAccountHandlersAndACMEPersistHelpers(t *testing.T) {
	cleanup := setupTLSTestDB(t)
	defer cleanup()
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&fixtures.CFPointingMember{}))
	router := setupTLSRouter()

	dnsAccount := &fixtures.DNSAccount{
		Name: "Cloudflare Main", Type: "cloudflare", Authorization: "sealed",
		VerificationStatus: fixtures.DNSAccountStatusReady,
		Scopes:             []fixtures.DNSAccountScope{{ID: "zone", Name: "saved.example.com"}},
	}
	require.NoError(t, db.DB(ctx).Create(dnsAccount).Error)

	rec, _ := doTLSJSON(t, router, http.MethodGet, "/d/dns-accounts/invalid/domains", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec, _ = doTLSJSON(t, router, http.MethodGet, "/d/dns-accounts/99999/domains", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	rec, msg := doTLSJSON(t, router, http.MethodGet, fmt.Sprintf("/d/dns-accounts/%d/domains", dnsAccount.ID), nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, errDNSAccountOperation, msg)
	var unchanged fixtures.DNSAccount
	err := db.DB(ctx).First(&unchanged, dnsAccount.ID).Error
	require.NoError(t, err)
	assert.Equal(t, dnsAccount.VerificationStatus, unchanged.VerificationStatus)
	assert.Equal(t, dnsAccount.Scopes, unchanged.Scopes)

	// Provider change returns 400.
	rec, msg = doTLSJSON(t, router, http.MethodPost, fmt.Sprintf("/d/dns-accounts/%d/update", dnsAccount.ID), dnsaccount.Input{
		Name: "Renamed", Type: "alidns", Authorization: `{"token":"x"}`,
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "DNS account provider cannot be changed", msg)

	// Deleting DNS account referenced by a pointing record returns 409 Conflict.
	member := &fixtures.CFPointingMember{GroupID: 1, ZoneDomainID: 1, DNSAccountID: &dnsAccount.ID}
	require.NoError(t, db.DB(ctx).Create(member).Error)
	rec, msg = doTLSJSON(t, router, http.MethodPost, fmt.Sprintf("/d/dns-accounts/%d/delete", dnsAccount.ID), nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, errDNSAccountUsedByDNS, msg)

	// persistAcmeAccountUpdates creates/saves key and links cert even if obtain later fails.
	cert := &cpcert.TLSCertificate{
		Name: "acme-persist", Provider: tlsProviderACME, PrimaryDomain: "acme.example.com",
		CertPEM: " ", KeyPEM: " ", DNSAccountID: 99999,
	}
	require.NoError(t, cpcert.CreateCertificate(ctx, cert))
	_, privPEM := generateTestCertificatePair(t, []string{"acme.example.com"})
	newAcc := &cpcert.AcmeAccount{Email: "ops@example.com"}
	require.NoError(t, persistAcmeAccountUpdates(ctx, cert, newAcc, "https://acme.example/acct/1", privPEM, ""))
	assert.NotZero(t, newAcc.ID)
	assert.Equal(t, newAcc.ID, cert.AcmeAccountID)

	// Closed DB on DNS account endpoints returns sanitized 500.
	sqlDB, err := db.DB(ctx).DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	rec, msg = doTLSJSON(t, router, http.MethodGet, "/d/dns-accounts", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, errDNSAccountOperation, msg)
}
