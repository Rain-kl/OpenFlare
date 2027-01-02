// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
)

func TestSiteOIDCAllowLists(t *testing.T) {
	for _, tc := range []struct {
		name, subjects, emails string
		claims                 siteClaims
		allow                  bool
	}{
		{"unrestricted", `[]`, `[]`, siteClaims{Subject: "123"}, true},
		{"missing subject", `[]`, `[]`, siteClaims{Email: "visitor@example.com", EmailVerified: true}, false},
		{"exact subject", `["Alice"]`, `[]`, siteClaims{Subject: "Alice"}, true},
		{"case sensitive", `["Alice"]`, `[]`, siteClaims{Subject: "alice"}, false},
		{"subject or email", `["Alice"]`, `["other@example.com"]`, siteClaims{Subject: "Alice"}, true},
		{"verified email", `["other"]`, `["alice@example.com"]`, siteClaims{"Alice", "Alice@example.com", true}, true},
		{"unverified email", `[]`, `["alice@example.com"]`, siteClaims{"Alice", "alice@example.com", false}, false},
		{"neither matches", `["other"]`, `["other@example.com"]`, siteClaims{"Alice", "alice@example.com", true}, false},
		{"corrupt policy", `null`, `[]`, siteClaims{Subject: "Alice"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.allow, tc.claims.allowed(&site.ProxyRoute{SiteOIDCSubjects: tc.subjects, SiteOIDCEmails: tc.emails}))
		})
	}
}

func TestSiteOIDCFlow(t *testing.T) {
	StopOauthCacheListener()
	identity.StopAuthSourceCacheListener()
	settings.StopSystemConfigCacheListener()
	resetOIDCProviderCacheForTest()
	t.Cleanup(resetOIDCProviderCacheForTest)
	oldPrefix := config.Config.App.APIPrefix
	config.Config.App.APIPrefix = "/custom"
	t.Cleanup(func() { config.Config.App.APIPrefix = oldPrefix })
	conn := testdb.OpenMigratedSQLite(t)
	cache, cleanup := setupOauthCacheTest(t)
	t.Cleanup(cleanup)
	seedTestAuthSource(t, conn)
	require.NoError(t, conn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyServerAddress).Update("value", "https://console.example.com/").Error)
	route := &fixtures.ProxyRoute{ID: 31, SiteName: "private", OriginURL: "https://origin.example.com", Enabled: true, EnableHTTPS: true,
		SiteAuthKey: strings.Repeat("1234567890abcdef", 4), SiteAuthTTLHours: 24, SiteOIDCSourceID: 100, SiteOIDCIssuer: testIssuerURL,
		SiteOIDCSubjects: `[]`, SiteOIDCEmails: `[]`}
	require.NoError(t, conn.Create(route).Error)
	require.NoError(t, conn.Create(&fixtures.ZoneDomain{ZoneID: 1, ProxyRouteID: &route.ID, Domain: "*.example.com"}).Error)
	require.NoError(t, conn.Create(&fixtures.ZoneDomain{ZoneID: 1, ProxyRouteID: &route.ID, Domain: "site.example"}).Error)
	// Same signed request and redemption as the Edge tests in policy/auth.rs.
	edge := siteAuthStart{
		RouteID: 31, Host: "site.example", Timestamp: 120, Next: "/dashboard?tab=a&sort=b%20c",
		Challenge: hashSessionToken(strings.Repeat("2a", 32)),
		Signature: "69851e42c0f6ebd62de342360e98993be69198ce4904dbb2771e68cd86cf2953",
	}
	_, err := edge.authorize(t.Context())
	require.NoError(t, err)
	require.Equal(t, "9e82a95b5286d821284c5c514ab93041aff396b7813514db55ee9d82a621864d",
		siteProof(route.SiteAuthKey, siteRedeemMessage(edge.RouteID, edge.Host, strings.Repeat("aa", 32))))
	var state string
	client := newMockOIDCClient(testIssuerURL, testClientID, &state, "42", "visitor", "visitor@example.com", "Visitor")
	// No platform session middleware: a site visitor must never require or gain a console account.
	r := testhelper.NewTestGinEngine(mockContextMiddleware(client))
	r.GET("/start", StartSiteAuth)
	r.GET("/callback", SiteAuthCallback)
	r.POST("/redeem", RedeemSiteTicket)
	const host, next = "app.example.com", "/private?x=1&y=a%20b"
	verifier := strings.Repeat("b", 64)
	challenge := hashSessionToken(verifier)
	startURL := func(domain, path string, timestamp int64) string {
		msg := fmt.Sprintf("site-access:%d:%s:%s:%d:%s", route.ID, domain, challenge, timestamp, path)
		return fmt.Sprintf("/start?route_id=%d&host=%s&challenge=%s&ts=%d&sig=%s&next=%s", route.ID, domain, challenge, timestamp, siteProof(route.SiteAuthKey, msg), url.QueryEscape(path))
	}
	now := time.Now().Unix()
	for _, path := range []string{startURL(host, next, now-120), startURL("sub."+host, next, now), startURL("attacker.org", next, now),
		startURL(host, "//attacker.org", now), startURL(host, "/%5cattacker.org", now), startURL(host, next, now) + "evil"} {
		require.Equal(t, http.StatusForbidden, performRequest(r, "GET", path, nil, nil, nil).Code)
	}
	start := func() *http.Cookie {
		w := performRequest(r, "GET", startURL(host, next, time.Now().Unix()), nil, nil, nil)
		require.Equal(t, http.StatusSeeOther, w.Code, w.Body.String())
		u, err := w.Result().Location()
		require.NoError(t, err)
		require.Equal(t, "https://console.example.com/custom/v1/site-auth/callback", u.Query().Get("redirect_uri"))
		require.Equal(t, "S256", u.Query().Get("code_challenge_method"))
		state = u.Query().Get("state")
		require.NotEmpty(t, state)
		require.Equal(t, state, u.Query().Get("nonce"))
		cookies := w.Result().Cookies()
		require.Len(t, cookies, 1)
		require.True(t, cookies[0].Secure && cookies[0].HttpOnly && cookies[0].Domain == "")
		return cookies[0]
	}
	callback := func(cookie *http.Cookie) *httptest.ResponseRecorder {
		return performRequest(r, "GET", "/callback?code=test-code&state="+state, nil, nil, []*http.Cookie{cookie})
	}
	issue := func() SiteTicketRequest {
		cookie := start()
		w := callback(cookie)
		require.Equal(t, http.StatusSeeOther, w.Code, w.Body.String())
		require.Empty(t, w.Result().Cookies())
		require.Equal(t, http.StatusBadRequest, callback(cookie).Code)
		u, err := w.Result().Location()
		require.NoError(t, err)
		require.Equal(t, "https://app.example.com/.openflare/site-auth", u.Scheme+"://"+u.Host+u.Path)
		ticket := u.Query().Get("ticket")
		require.Len(t, ticket, 64)
		proof := siteProof(route.SiteAuthKey, fmt.Sprintf("site-redeem:%d:%s:%s", route.ID, host, ticket))
		return SiteTicketRequest{RouteID: route.ID, Host: host, Ticket: ticket, Verifier: verifier, Proof: proof}
	}
	redeem := func(req SiteTicketRequest) *httptest.ResponseRecorder {
		body, err := json.Marshal(req)
		require.NoError(t, err)
		return performRequest(r, "POST", "/redeem", body, map[string]string{"Content-Type": "application/json"}, nil)
	}
	cookie := start()
	cookie.Value = "another-browser"
	require.Equal(t, http.StatusForbidden, callback(cookie).Code)
	cookie = start()
	_, err = processOAuthCallback(t.Context(), CallbackRequest{State: state, Code: "test-code"}, 0, cookie.Value)
	require.Error(t, err)
	req := issue()
	other := req
	other.Verifier = strings.Repeat("c", 64)
	require.Equal(t, http.StatusForbidden, redeem(other).Code)
	other = req
	other.Host = "other.example.com"
	require.Equal(t, http.StatusForbidden, redeem(other).Code)
	w := redeem(req)
	require.Equal(t, http.StatusOK, w.Code)
	require.JSONEq(t, `{"error_msg":"","data":{"next":"/private?x=1&y=a%20b"}}`, w.Body.String())
	require.Equal(t, http.StatusForbidden, redeem(req).Code)
	req = issue()
	cache.FastForward(61 * time.Second)
	require.Equal(t, http.StatusForbidden, redeem(req).Code)
	req = issue()
	require.NoError(t, conn.Model(route).Update("site_auth_key", strings.Repeat("d", 64)).Error)
	require.Equal(t, http.StatusForbidden, redeem(req).Code)
	require.NoError(t, conn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyOIDCLoginEnabled).Update("value", "false").Error)
	require.Equal(t, http.StatusSeeOther, callback(start()).Code, "console OIDC login toggle must not disable site access")
	require.NoError(t, conn.Model(route).Update("site_oidc_subjects", `["other"]`).Error)
	require.Equal(t, http.StatusForbidden, callback(start()).Code)
	cookie = start()
	require.NoError(t, conn.Model(&fixtures.AuthSource{}).Where("id = ?", 100).Update("is_active", false).Error)
	require.Equal(t, http.StatusForbidden, callback(cookie).Code)
	require.NoError(t, conn.Delete(&fixtures.AuthSource{}, 100).Error)
	require.Equal(t, http.StatusForbidden, performRequest(r, "GET", startURL(host, next, time.Now().Unix()), nil, nil, nil).Code)
	var accounts int64
	require.NoError(t, conn.Model(&fixtures.ExternalAccount{}).Where("auth_source_id = ?", 100).Count(&accounts).Error)
	require.Zero(t, accounts)
}

func TestSiteOIDCCustomHTTPSPort(t *testing.T) {
	StopOauthCacheListener()
	identity.StopAuthSourceCacheListener()
	settings.StopSystemConfigCacheListener()
	resetOIDCProviderCacheForTest()
	t.Cleanup(resetOIDCProviderCacheForTest)
	conn := testdb.OpenMigratedSQLite(t)
	_, cleanup := setupOauthCacheTest(t)
	t.Cleanup(cleanup)
	seedTestAuthSource(t, conn)
	require.NoError(t, conn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyServerAddress).Update("value", "https://console.example.com/").Error)
	route := &fixtures.ProxyRoute{ID: 32, SiteName: "port-site", OriginURL: "https://origin.example.com", Enabled: true, EnableHTTPS: true,
		SiteAuthKey: strings.Repeat("1234567890abcdef", 4), SiteAuthTTLHours: 24, SiteOIDCSourceID: 100, SiteOIDCIssuer: testIssuerURL,
		SiteOIDCSubjects: `[]`, SiteOIDCEmails: `[]`}
	require.NoError(t, conn.Create(route).Error)
	require.NoError(t, conn.Create(&fixtures.ZoneDomain{ZoneID: 1, ProxyRouteID: &route.ID, Domain: "port.example.com"}).Error)
	var state string
	client := newMockOIDCClient(testIssuerURL, testClientID, &state, "42", "visitor", "visitor@example.com", "Visitor")
	r := testhelper.NewTestGinEngine(mockContextMiddleware(client))
	r.GET("/start", StartSiteAuth)
	r.GET("/callback", SiteAuthCallback)
	r.POST("/redeem", RedeemSiteTicket)
	verifier := strings.Repeat("b", 64)
	challenge := hashSessionToken(verifier)
	now := time.Now().Unix()
	const host, port, next = "port.example.com", 9443, "/app"
	authority := fmt.Sprintf("%s:%d", host, port)
	sig := siteProof(route.SiteAuthKey, fmt.Sprintf("site-access:%d:%s:%s:%d:%s", route.ID, authority, challenge, now, next))
	// Reject invalid or default 443 explicit ports using the exact signed authority format.
	for _, badPort := range []int{443, 65536, -1} {
		badAuthority := fmt.Sprintf("%s:%d", host, badPort)
		badSig := siteProof(route.SiteAuthKey, fmt.Sprintf("site-access:%d:%s:%s:%d:%s", route.ID, badAuthority, challenge, now, next))
		urlStr := fmt.Sprintf("/start?route_id=%d&host=%s&port=%d&challenge=%s&ts=%d&sig=%s&next=%s", route.ID, host, badPort, challenge, now, badSig, next)
		require.Equal(t, http.StatusForbidden, performRequest(r, "GET", urlStr, nil, nil, nil).Code)
	}
	w := performRequest(r, "GET", fmt.Sprintf("/start?route_id=%d&host=%s&port=%d&challenge=%s&ts=%d&sig=%s&next=%s", route.ID, host, port, challenge, now, sig, next), nil, nil, nil)
	require.Equal(t, http.StatusSeeOther, w.Code, w.Body.String())
	u, err := w.Result().Location()
	require.NoError(t, err)
	state = u.Query().Get("state")
	cookie := w.Result().Cookies()[0]
	cb := performRequest(r, "GET", "/callback?code=test-code&state="+state, nil, nil, []*http.Cookie{cookie})
	require.Equal(t, http.StatusSeeOther, cb.Code, cb.Body.String())
	loc, err := cb.Result().Location()
	require.NoError(t, err)
	require.Equal(t, "https://port.example.com:9443/.openflare/site-auth", loc.Scheme+"://"+loc.Host+loc.Path)
	ticket := loc.Query().Get("ticket")
	proof := siteProof(route.SiteAuthKey, siteRedeemMessage(route.ID, authority, ticket))
	// Redeeming without the bound port must fail.
	mismatch, _ := json.Marshal(SiteTicketRequest{RouteID: route.ID, Host: host, Ticket: ticket, Verifier: verifier, Proof: proof})
	require.Equal(t, http.StatusForbidden, performRequest(r, "POST", "/redeem", mismatch, map[string]string{"Content-Type": "application/json"}, nil).Code)
	body, _ := json.Marshal(SiteTicketRequest{RouteID: route.ID, Host: host, Port: port, Ticket: ticket, Verifier: verifier, Proof: proof})
	ok := performRequest(r, "POST", "/redeem", body, map[string]string{"Content-Type": "application/json"}, nil)
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
}
