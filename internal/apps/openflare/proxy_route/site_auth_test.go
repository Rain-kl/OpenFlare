// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"encoding/json"
	"strings"
	"testing"

	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
)

func TestApplyProxyRouteAuthPreservesAndRotatesKey(t *testing.T) {
	ttl := 24
	input := Input{EnableHTTPS: true, BasicAuthUsername: "visitor", BasicAuthPassword: "secret", SiteAuthTTLHours: &ttl}
	var route cpsite.ProxyRoute
	if err := applyProxyRouteAuth(t.Context(), &route, &input); err != nil {
		t.Fatal(err)
	}
	key := route.SiteAuthKey
	if route.SiteAuthTTLHours != ttl || len(key) != 64 {
		t.Fatal("identity verification must store the requested lifetime and a random signing key")
	}

	route.BasicAuthUsername, route.BasicAuthPassword = input.BasicAuthUsername, input.BasicAuthPassword
	legacyInput := Input{EnableHTTPS: true}
	if err := applyProxyRouteAuth(t.Context(), &route, &legacyInput); err != nil {
		t.Fatal(err)
	}
	if route.SiteAuthTTLHours != ttl || route.SiteAuthKey != key || legacyInput.BasicAuthPassword != input.BasicAuthPassword {
		t.Error("an unrelated update from a legacy client must preserve identity verification")
	}

	input.BasicAuthPassword = "new-password"
	if err := applyProxyRouteAuth(t.Context(), &route, &input); err != nil {
		t.Fatal(err)
	}
	if route.SiteAuthKey == key {
		t.Error("changing the password must invalidate previously issued cookies")
	}
}

func TestSiteOIDCRequiresExplicitPolicy(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"subjects":[],"emails":[]}`, `{"source_id":1}`,
		`{"source_id":1,"subjects":null,"emails":[]}`,
		`{"source_id":0,"subjects":[],"emails":null}`,
	} {
		var input Input
		require.Error(t, json.Unmarshal([]byte(`{"site_oidc":`+raw+`}`), &input), raw)
	}
	for _, raw := range []string{"null", `""`, `{"sub":"alice"}`} {
		_, err := decodeStoredSiteOIDC(&cpsite.ProxyRoute{SiteOIDCSourceID: 1, SiteOIDCSubjects: raw, SiteOIDCEmails: "[]"})
		require.Error(t, err)
	}

	var clear Input
	require.NoError(t, json.Unmarshal([]byte(`{"site_oidc":{"source_id":0,"subjects":[],"emails":[]}}`), &clear))
	route := cpsite.ProxyRoute{SiteOIDCSourceID: 1, SiteOIDCIssuer: "https://id.example", SiteOIDCSubjects: "[]",
		SiteOIDCEmails: "[]", SiteAuthKey: "previous", SiteAuthTTLHours: 24}
	require.NoError(t, applyProxyRouteAuth(t.Context(), &route, &clear))
	require.Zero(t, route.SiteOIDCSourceID)
	require.Empty(t, route.SiteOIDCIssuer)
	require.Empty(t, route.SiteAuthKey)
	require.Zero(t, route.SiteAuthTTLHours)
}

func TestSiteOIDCRejectsMixedModesAndInvalidPolicies(t *testing.T) {
	oidc := &SiteOIDCConfig{SourceID: 42}
	zero, tooLong := 0, 721
	for _, input := range []Input{
		{SiteOIDC: oidc},
		{SiteOIDC: oidc, EnableHTTPS: true, SiteAuthTTLHours: &zero},
		{SiteOIDC: oidc, EnableHTTPS: true, SiteAuthTTLHours: &tooLong},
		{SiteOIDC: oidc, EnableHTTPS: true, BasicAuthEnabled: true},
		{SiteOIDC: oidc, EnableHTTPS: true, BasicAuthUsername: "user"},
		{SiteOIDC: oidc, EnableHTTPS: true, BasicAuthPassword: "pass"},
		{SiteOIDC: &SiteOIDCConfig{Subjects: []string{"user"}}, EnableHTTPS: true},
	} {
		require.Error(t, applyProxyRouteAuth(t.Context(), &cpsite.ProxyRoute{}, &input))
	}

	full := make([]string, 101)
	for i := range full {
		full[i] = "user@example.com"
	}
	for _, email := range []bool{false, true} {
		_, err := encodeSiteOIDCList(full, email)
		require.Error(t, err)
		_, err = encodeSiteOIDCList(full[:100], email)
		require.NoError(t, err)
		_, err = encodeSiteOIDCList([]string{"   "}, email)
		require.Error(t, err)
	}
	for _, email := range []string{"user", "user@domain", "User <user@example.com>", "a@@example.com"} {
		_, err := encodeSiteOIDCList([]string{email}, true)
		require.Error(t, err, email)
	}
	for _, subject := range []string{"a\x00b", strings.Repeat("a", 256)} {
		_, err := encodeSiteOIDCList([]string{subject}, false)
		require.Error(t, err, subject)
	}
}

func TestSiteOIDCPinsIssuerAndRequiresActiveSource(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	source := fixtures.AuthSource{
		Name: "work", Type: "oidc", ClientID: "app", ClientSecret: "secret", OpenIDDiscoveryURL: "https://issuer.example",
	}
	require.NoError(t, conn.Create(&source).Error)
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyServerAddress, "https://console.example"))
	var route cpsite.ProxyRoute
	apply := func(id uint64) error {
		input := Input{EnableHTTPS: true, SiteOIDC: &SiteOIDCConfig{SourceID: id, Subjects: []string{"alice"}}}
		return applyProxyRouteAuth(ctx, &route, &input)
	}
	require.EqualError(t, apply(source.ID+1), errProxyRouteOIDCSource)
	require.EqualError(t, apply(source.ID), errProxyRouteOIDCSource)
	require.NoError(t, conn.Model(&source).Updates(map[string]any{"type": "other", "is_active": true}).Error)
	require.EqualError(t, apply(source.ID), errProxyRouteOIDCSource)
	require.NoError(t, conn.Model(&source).Update("type", "oidc").Error)
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyServerAddress, "http://console.example"))
	require.EqualError(t, apply(source.ID), errProxyRouteOIDCOrigin)
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyServerAddress, "https://console.example"))
	require.NoError(t, apply(source.ID))
	key := route.SiteAuthKey

	require.NoError(t, conn.Model(&source).Update("openid_discovery_url", "https://new.example").Error)
	require.EqualError(t, apply(source.ID), errProxyRouteOIDCIssuer)
	// Omitting site_oidc preserves the stored policy without failing on issuer drift or deactivated sources.
	require.NoError(t, applyProxyRouteAuth(ctx, &route, &Input{EnableHTTPS: true}))
	require.Equal(t, key, route.SiteAuthKey)
	require.Equal(t, "https://issuer.example", route.SiteOIDCIssuer)

	require.NoError(t, conn.Model(&source).Update("is_active", false).Error)
	require.NoError(t, applyProxyRouteAuth(ctx, &route, &Input{EnableHTTPS: true}))
	require.Equal(t, key, route.SiteAuthKey)

	next := fixtures.AuthSource{Name: "new", Type: "oidc", IsActive: true, ClientID: "app", ClientSecret: "secret", OpenIDDiscoveryURL: "https://new.example"}
	require.NoError(t, conn.Create(&next).Error)
	require.NoError(t, apply(next.ID))
	require.Equal(t, "https://new.example", route.SiteOIDCIssuer)
	require.NotEqual(t, key, route.SiteAuthKey)
	// Console OIDC login toggle must not block site OIDC policy management.
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyOIDCLoginEnabled, "false"))
	require.NoError(t, apply(next.ID))
}
