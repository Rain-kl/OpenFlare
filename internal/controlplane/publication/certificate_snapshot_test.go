// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	oftls "github.com/Rain-kl/OpenFlare/internal/apps/openflare/tls"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildCertificateSupportFilesValidatesKeyAndOmitsPrivateKey(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	require.NoError(t, db.DB(context.Background()).AutoMigrate(&fixtures.TLSCertificate{}))

	oldSecret := config.Config.App.SessionSecret
	config.Config.App.SessionSecret = "test-session-secret-for-tls-seal"
	t.Cleanup(func() { config.Config.App.SessionSecret = oldSecret })

	ctx := context.Background()
	certPEM, keyPEM := generateTestCertKeyPairForSnapshot(t)
	certificate, err := oftls.CreateCertificate(ctx, oftls.CertificateInput{
		Name:    "publish-cert",
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
	})
	require.NoError(t, err)

	files, err := buildCertificateSupportFiles(ctx, []snapshotRoute{
		{DomainCertIDs: []uint{certificate.ID}},
	})
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, fmt.Sprintf("%d.crt", certificate.ID), files[0].Path)
	assert.Equal(t, strings.TrimSpace(certPEM)+"\n", files[0].Content)
	assert.NotContains(t, files[0].Content, "PRIVATE KEY")
	assert.NotContains(t, files[0].Content, "enc:v1:")

	_, wrongKeyPEM := generateTestCertKeyPairForSnapshotForDomain(t, "other.example.com")
	require.NoError(t, db.DB(ctx).Model(&fixtures.TLSCertificate{}).Where("id = ?", certificate.ID).Update("key_pem", wrongKeyPEM).Error)
	_, err = buildCertificateSupportFiles(ctx, []snapshotRoute{
		{DomainCertIDs: []uint{certificate.ID}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "key pair mismatch")
}

func TestBuildSnapshotReadsZoneDomainCertificates(t *testing.T) {
	cleanup := setupConfigVersionTestDB(t)
	defer cleanup()
	ctx := context.Background()
	require.NoError(t, db.DB(ctx).AutoMigrate(&fixtures.TLSCertificate{}))

	oldSecret := config.Config.App.SessionSecret
	config.Config.App.SessionSecret = "test-session-secret-for-zone-domain-snapshots"
	t.Cleanup(func() { config.Config.App.SessionSecret = oldSecret })

	firstCertPEM, firstKeyPEM := generateTestCertKeyPairForSnapshotForDomain(t, "one.example.com")
	first, err := oftls.CreateCertificate(ctx, oftls.CertificateInput{Name: "first", CertPEM: firstCertPEM, KeyPEM: firstKeyPEM})
	require.NoError(t, err)
	secondCertPEM, secondKeyPEM := generateTestCertKeyPairForSnapshotForDomain(t, "two.example.com")
	second, err := oftls.CreateCertificate(ctx, oftls.CertificateInput{Name: "second", CertPEM: secondCertPEM, KeyPEM: secondKeyPEM})
	require.NoError(t, err)

	route := &cpsite.ProxyRoute{SiteName: "tls-site", OriginURL: "http://origin:8080", Upstreams: `["http://origin:8080"]`, Enabled: true, EnableHTTPS: true}
	require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
	zone := &fixtures.Zone{Domain: "example.com"}
	require.NoError(t, db.DB(ctx).Create(zone).Error)
	require.NoError(t, db.DB(ctx).Create(&fixtures.ZoneDomain{ZoneID: zone.ID, ProxyRouteID: &route.ID, Domain: "one.example.com", CertID: &first.ID}).Error)
	require.NoError(t, db.DB(ctx).Create(&fixtures.ZoneDomain{ZoneID: zone.ID, ProxyRouteID: &route.ID, Domain: "two.example.com", CertID: &second.ID}).Error)

	bundle, err := buildCurrentConfigBundle(ctx)
	require.NoError(t, err)
	var document snapshotDocument
	require.NoError(t, json.Unmarshal([]byte(bundle.SnapshotJSON), &document))
	require.Len(t, document.Routes, 1)
	assert.Equal(t, []string{"one.example.com", "two.example.com"}, document.Routes[0].Domains)
	assert.Equal(t, []uint{first.ID, second.ID}, document.Routes[0].DomainCertIDs)
	// Each domain still has to match its own certificate, even when another one is valid.
	require.NoError(t, db.DB(ctx).Model(&fixtures.ZoneDomain{}).Where("domain = ?", "two.example.com").Update("cert_id", first.ID).Error)
	_, err = buildCurrentConfigBundle(ctx)
	require.ErrorContains(t, err, "does not cover two.example.com")
}

func generateTestCertKeyPairForSnapshot(t *testing.T) (certPEM string, keyPEM string) {
	t.Helper()
	return generateTestCertKeyPairForSnapshotForDomain(t, "test.example.com")
}

func generateTestCertKeyPairForSnapshotForDomain(t *testing.T, domain string) (certPEM string, keyPEM string) {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: domain},
		DNSNames:     []string{domain},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	require.NoError(t, err)
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)}))
	return certPEM, keyPEM
}
