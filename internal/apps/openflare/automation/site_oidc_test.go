// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"encoding/json"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/proxy_route"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSiteOIDCRoundTrip(t *testing.T) {
	const host = "app.example.com"
	certPEM, keyPEM := generateSelfSignedTestCert(t, host)
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		zone := fixtures.Zone{Domain: "example.com"}
		require.NoError(t, conn.Create(&zone).Error)
		cert := fixtures.TLSCertificate{Name: host, CertPEM: certPEM, KeyPEM: keyPEM}
		require.NoError(t, conn.Create(&cert).Error)
		domain := fixtures.ZoneDomain{ZoneID: zone.ID, Domain: host, CertID: &cert.ID}
		require.NoError(t, conn.Create(&domain).Error)
		source := fixtures.AuthSource{
			Name: "work", Type: "oidc", IsActive: true, ClientID: "app", ClientSecret: "provider-secret",
			OpenIDDiscoveryURL: "https://id.example.com/tenant/.well-known/openid-configuration",
		}
		require.NoError(t, conn.Create(&source).Error)
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyServerAddress, "https://console.example.com"))
		input := proxy_route.Input{
			SiteName: "private", Enabled: true, EnableHTTPS: true, ZoneDomainIDs: []uint{domain.ID}, OriginURL: "http://origin.example.com",
			SiteOIDC: &proxy_route.SiteOIDCConfig{SourceID: source.ID, Subjects: []string{" User-A "}, Emails: []string{" A@Example.com "}},
		}
		view, err := proxy_route.CreateProxyRoute(ctx, input)
		require.NoError(t, err)
		require.Equal(t, 24, view.SiteAuthTTLHours)
		require.Equal(t, &proxy_route.SiteOIDCConfig{SourceID: source.ID, Subjects: []string{"User-A"}, Emails: []string{"a@example.com"}}, view.SiteOIDC)
		load := func() *cpsite.ProxyRoute {
			t.Helper()
			route, err := cpsite.GetProxyRouteByID(ctx, view.ID)
			require.NoError(t, err)
			return route
		}
		original := load()
		require.Len(t, original.SiteAuthKey, 64)
		require.Equal(t, "https://id.example.com/tenant", original.SiteOIDCIssuer)
		routes, err := cpsite.ListSnapshotRoutes(ctx)
		require.NoError(t, err)
		require.Len(t, routes, 1)
		require.Equal(t, source.ID, routes[0].SiteOIDCSourceID)

		id := decimalID(view.ID)
		detail, failure := getSite(ctx, identity{}, map[string]string{"site_id": id})
		require.Nil(t, failure)
		encoded, err := json.Marshal(detail)
		require.NoError(t, err)
		require.Contains(t, string(encoded), `"auth_mode":"oidc"`)
		require.Contains(t, string(encoded), `"auth_ttl_hours":24`)
		for _, secret := range []string{original.SiteAuthKey, source.ClientSecret, "a@example.com", "User-A"} {
			require.NotContains(t, string(encoded), secret)
		}
		_, failure = updateSite(ctx, identity{}, map[string]string{"site_id": id, "site_name": "renamed"})
		require.Nil(t, failure)
		_, failure = setSiteAuth(ctx, identity{}, map[string]string{"site_id": id, "mode": "off"})
		require.NotNil(t, failure)
		after := load()
		require.Equal(t, "renamed", after.SiteName)
		require.Equal(t, original.OriginURL, after.OriginURL)
		require.Equal(t, original.Upstreams, after.Upstreams)
		require.Equal(t, original.SiteAuthKey, after.SiteAuthKey)
		require.Equal(t, original.SiteOIDCIssuer, after.SiteOIDCIssuer)
		require.Equal(t, original.SiteOIDCSubjects, after.SiteOIDCSubjects)
		require.Equal(t, original.SiteOIDCEmails, after.SiteOIDCEmails)

		input.SiteOIDC = &proxy_route.SiteOIDCConfig{SourceID: source.ID, Subjects: []string{}, Emails: []string{}}
		_, err = proxy_route.UpdateProxyRoute(ctx, view.ID, input)
		require.NoError(t, err)
		unrestricted := load()
		require.Equal(t, "[]", unrestricted.SiteOIDCSubjects)
		require.Equal(t, "[]", unrestricted.SiteOIDCEmails)
		require.NotEqual(t, original.SiteAuthKey, unrestricted.SiteAuthKey)
		updated, err := cpsite.UpdateProxyRouteRecord(ctx, original, original.SiteAuthKey)
		require.NoError(t, err)
		require.False(t, updated, "a stale save must not roll back the new policy or signing key")

		input.SiteOIDC = nil
		ttl := 720
		input.SiteAuthTTLHours = &ttl
		legacy, err := proxy_route.UpdateProxyRoute(ctx, view.ID, input)
		require.NoError(t, err)
		require.NotNil(t, legacy.SiteOIDC)
		require.Equal(t, source.ID, legacy.SiteOIDC.SourceID)
		require.Equal(t, ttl, legacy.SiteAuthTTLHours)
		require.NotEqual(t, unrestricted.SiteAuthKey, load().SiteAuthKey)
		ttl = 0
		_, err = proxy_route.UpdateProxyRoute(ctx, view.ID, input)
		require.Error(t, err, "an omitted policy cannot turn authentication off")
		input.SiteOIDC = &proxy_route.SiteOIDCConfig{SourceID: 0, Subjects: []string{}, Emails: []string{}}
		cleared, err := proxy_route.UpdateProxyRoute(ctx, view.ID, input)
		require.NoError(t, err)
		require.Nil(t, cleared.SiteOIDC)
		require.Empty(t, load().SiteAuthKey)

		// Unrelated JSON updates omitting auth fields must preserve Basic Auth as well.
		var basicInput proxy_route.Input
		require.NoError(t, json.Unmarshal([]byte(`{"site_name":"basic-site","zone_domain_ids":[`+decimalID(domain.ID)+`],"origin_url":"http://origin.example.com","enabled":true,"enable_https":true,"basic_auth_enabled":true,"basic_auth_username":"u","basic_auth_password":"p"}`), &basicInput))
		_, err = proxy_route.UpdateProxyRoute(ctx, view.ID, basicInput)
		require.NoError(t, err)
		var renameOnly proxy_route.Input
		require.NoError(t, json.Unmarshal([]byte(`{"site_name":"basic-renamed","zone_domain_ids":[`+decimalID(domain.ID)+`],"origin_url":"http://origin.example.com","enabled":true,"enable_https":true}`), &renameOnly))
		_, err = proxy_route.UpdateProxyRoute(ctx, view.ID, renameOnly)
		require.NoError(t, err)
		basicAfter := load()
		require.Equal(t, "basic-renamed", basicAfter.SiteName)
		require.True(t, basicAfter.BasicAuthEnabled)
		require.Equal(t, "u", basicAfter.BasicAuthUsername)
		require.Equal(t, "p", basicAfter.BasicAuthPassword)
	})
}
