// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setDemoModeForTest(t *testing.T, enabled bool) {
	t.Helper()
	prevDemo := config.Config.DemoMode
	prevPrefix := config.Config.App.APIPrefix
	config.Config.DemoMode = enabled
	t.Cleanup(func() {
		config.Config.DemoMode = prevDemo
		config.Config.App.APIPrefix = prevPrefix
	})
}

func newTestDemoRouter(register func(r *gin.Engine)) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.RedirectTrailingSlash = false
	r.Use(errorHandlerMiddleware(), loggerMiddleware(), demoModeMiddleware())
	if register != nil {
		register(r)
	}
	return r
}

func TestDemoWhitelistInventoryMatchesRegisteredRoutes(t *testing.T) {
	setDemoModeForTest(t, true)
	config.Config.App.APIPrefix = "/api"

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.RedirectTrailingSlash = false
	registerRoutes(r)

	registered := make(map[demoRouteKey]bool)
	for _, route := range r.Routes() {
		registered[demoRouteKey{
			method: route.Method,
			path:   normalizeCanonicalPath(route.Path),
		}] = true
	}

	for key := range demoWhitelistedRoutes {
		assert.True(t, registered[key], "whitelisted route %s %s is not registered in router", key.method, key.path)

		assert.False(t, strings.HasPrefix(key.path, "/api/v1/admin"), "admin route %s %s must not be whitelisted", key.method, key.path)
		assert.NotEqual(t, "/mcp", key.path, "MCP route must not be whitelisted")
		assert.False(t, strings.HasPrefix(key.path, "/.well-known"), "well-known route %s %s must not be whitelisted", key.method, key.path)
		assert.False(t, strings.HasPrefix(key.path, "/oauth/automation"), "automation oauth route %s %s must not be whitelisted", key.method, key.path)
		assert.False(t, strings.HasPrefix(key.path, "/automation"), "automation browser route %s %s must not be whitelisted", key.method, key.path)
		assert.False(t, strings.HasPrefix(key.path, "/api/v1/automation"), "automation API route %s %s must not be whitelisted", key.method, key.path)

		if key.method != http.MethodGet {
			isEdgeProtocol := strings.HasPrefix(key.path, "/api/v1/agent/") ||
				strings.HasPrefix(key.path, "/api/v1/tunnel/") ||
				strings.HasPrefix(key.path, "/api/v1/dns-agent/")
			assert.True(t, isEdgeProtocol, "non-GET route %s %s must be an agent/tunnel/dns-agent protocol endpoint", key.method, key.path)
			assert.NotEqual(t, "/api/v1/agent/nodes/register", key.path)
			assert.NotEqual(t, "/api/v1/dns-agent/register", key.path)
			assert.NotEqual(t, "/api/v1/agent/exec/result", key.path)
		}
	}
}

func TestDemoModeBlocksDisallowedRoutesAndTranslates403(t *testing.T) {
	setDemoModeForTest(t, true)
	config.Config.App.APIPrefix = "/api"

	r := newTestDemoRouter(func(e *gin.Engine) {
		e.GET("/metrics", func(c *gin.Context) { c.String(http.StatusOK, "metrics") })
		e.GET("/readyz", func(c *gin.Context) { c.String(http.StatusOK, "ready") })
		e.GET("/f/:id", func(c *gin.Context) { c.String(http.StatusOK, "file") })
		e.POST("/mcp", func(c *gin.Context) { c.String(http.StatusOK, "mcp") })
		e.GET("/.well-known/oauth-authorization-server", func(c *gin.Context) { c.String(http.StatusOK, "wk") })

		v1 := e.Group("/api/v1")
		v1.POST("/user/login", func(c *gin.Context) { c.String(http.StatusOK, "login") })
		v1.POST("/user/send-email-code", func(c *gin.Context) { c.String(http.StatusOK, "email") })
		v1.GET("/oauth/login", func(c *gin.Context) { c.String(http.StatusOK, "oauth") })
		v1.GET("/admin/db-manage/query", func(c *gin.Context) { c.String(http.StatusOK, "sql") })
		v1.GET("/admin/system-configs", func(c *gin.Context) { c.String(http.StatusOK, "configs") })
		v1.GET("/admin/logs", func(c *gin.Context) { c.String(http.StatusOK, "logs") })
		v1.GET("/admin/update", func(c *gin.Context) { c.String(http.StatusOK, "update") })
		v1.GET("/d/status", func(c *gin.Context) { c.String(http.StatusOK, "status") })
		v1.GET("/d/nodes/bootstrap-token", func(c *gin.Context) { c.String(http.StatusOK, "bootstrap") })
		v1.GET("/d/tls-certificates/:id/content", func(c *gin.Context) { c.String(http.StatusOK, "key") })
		v1.GET("/d/waf/attack-logs/:id/request", func(c *gin.Context) { c.String(http.StatusOK, "req") })
		v1.GET("/d/tunnels/:id/deploy", func(c *gin.Context) { c.String(http.StatusOK, "deploy") })
		v1.GET("/d/pages/:id/source", func(c *gin.Context) { c.String(http.StatusOK, "source") })
		v1.GET("/d/smartdns/discovery-token", func(c *gin.Context) { c.String(http.StatusOK, "dns-tok") })
		v1.GET("/d/smartdns/settings", func(c *gin.Context) { c.String(http.StatusOK, "dns-settings") })
		v1.POST("/d/smartdns/simulate", func(c *gin.Context) { c.String(http.StatusOK, "sim") })
		v1.POST("/d/network-tools/ping", func(c *gin.Context) { c.String(http.StatusOK, "ping") })
		v1.GET("/d/network-tools/lookup/ip", func(c *gin.Context) { c.String(http.StatusOK, "lookup") })
		v1.POST("/d/remote-exec", func(c *gin.Context) { c.String(http.StatusOK, "exec") })
		v1.POST("/d/nodes/:id/delete", func(c *gin.Context) { c.String(http.StatusOK, "del") })
		v1.POST("/agent/nodes/register", func(c *gin.Context) { c.String(http.StatusOK, "reg") })
		v1.POST("/dns-agent/register", func(c *gin.Context) { c.String(http.StatusOK, "dns-reg") })
		v1.POST("/agent/exec/result", func(c *gin.Context) { c.String(http.StatusOK, "exec-res") })
	})

	blockedCases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/metrics"},
		{http.MethodGet, "/readyz"},
		{http.MethodGet, "/f/1"},
		{http.MethodPost, "/mcp"},
		{http.MethodGet, "/.well-known/oauth-authorization-server"},
		{http.MethodPost, "/api/v1/user/login"},
		{http.MethodPost, "/api/v1/user/send-email-code"},
		{http.MethodGet, "/api/v1/oauth/login"},
		{http.MethodGet, "/api/v1/admin/db-manage/query"},
		{http.MethodGet, "/api/v1/admin/system-configs"},
		{http.MethodGet, "/api/v1/admin/logs"},
		{http.MethodGet, "/api/v1/admin/update"},
		{http.MethodGet, "/api/v1/d/status"},
		{http.MethodGet, "/api/v1/d/nodes/bootstrap-token"},
		{http.MethodGet, "/api/v1/d/tls-certificates/1/content"},
		{http.MethodGet, "/api/v1/d/waf/attack-logs/1/request"},
		{http.MethodGet, "/api/v1/d/tunnels/1/deploy"},
		{http.MethodGet, "/api/v1/d/pages/1/source"},
		{http.MethodGet, "/api/v1/d/smartdns/discovery-token"},
		{http.MethodGet, "/api/v1/d/smartdns/settings"},
		{http.MethodPost, "/api/v1/d/smartdns/simulate"},
		{http.MethodPost, "/api/v1/d/network-tools/ping"},
		{http.MethodGet, "/api/v1/d/network-tools/lookup/ip"},
		{http.MethodPost, "/api/v1/d/remote-exec"},
		{http.MethodPost, "/api/v1/d/nodes/1/delete"},
		{http.MethodPost, "/api/v1/agent/nodes/register"},
		{http.MethodPost, "/api/v1/dns-agent/register"},
		{http.MethodPost, "/api/v1/agent/exec/result"},
	}

	for _, tc := range blockedCases {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusForbidden, w.Code, "expected 403 for %s %s", tc.method, tc.path)
	}

	// Verify localized 403 error message in en and zh-CN.
	for _, tc := range []struct {
		acceptLang string
		wantMsg    string
	}{
		{"en", "demo mode is read-only; this action is disabled"},
		{"zh-CN", "当前为只读演示模式，该操作已禁用"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/d/nodes/1/delete", nil)
		req.Header.Set("Accept-Language", tc.acceptLang)
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		var resp response.Any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, tc.wantMsg, resp.ErrorMsg)
	}

	// Turning demo mode off allows handlers normally.
	config.Config.DemoMode = false
	wOff := httptest.NewRecorder()
	r.ServeHTTP(wOff, httptest.NewRequest(http.MethodGet, "/api/v1/d/status", nil))
	assert.Equal(t, http.StatusOK, wOff.Code)
}

func TestDemoModeUnmatchedRoutesAndTrailingSlashAndCustomPrefix(t *testing.T) {
	setDemoModeForTest(t, true)
	config.Config.App.APIPrefix = "/custom-api"

	r := newTestDemoRouter(func(e *gin.Engine) {
		e.NoRoute(func(c *gin.Context) {
			c.String(http.StatusOK, "spa:"+c.Request.URL.Path)
		})
		nodes := e.Group("/custom-api/v1/d/nodes")
		httpx.RegisterCollection(nodes, http.MethodGet, func(c *gin.Context) {
			c.JSON(http.StatusOK, response.OK([]map[string]any{{"id": 1, "access_token": "tok"}}))
		})
	})

	// Frontend SPA GET/HEAD pass to NoRoute.
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/nodes", nil))
		assert.Equal(t, http.StatusOK, w.Code)
	}

	// Unmatched mutating or backend-prefixed paths return 403.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/nodes"},
		{http.MethodGet, "/custom-api/v1/unknown"},
		{http.MethodGet, "/api/v1/unknown"},
		{http.MethodGet, "/f/unknown"},
		{http.MethodGet, "/mcp/extra"},
		{http.MethodGet, "/.well-known/extra"},
		{http.MethodGet, "/automation/authorize"},
		{http.MethodGet, "/oauth/unknown"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		assert.Equal(t, http.StatusForbidden, w.Code, "expected 403 for unmatched %s %s", tc.method, tc.path)
	}

	// Both trailing slash and non-trailing slash work with custom API prefix and still scrub tokens.
	for _, path := range []string{"/custom-api/v1/d/nodes", "/custom-api/v1/d/nodes/"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, w.Code, path)
		assert.NotContains(t, w.Body.String(), `"tok"`)
	}
}

func TestDemoModeResponseTransformsAndFailClosed(t *testing.T) {
	setDemoModeForTest(t, true)
	config.Config.App.APIPrefix = "/api"

	r := newTestDemoRouter(func(e *gin.Engine) {
		v1 := e.Group("/api/v1")
		v1.GET("/config/public", func(c *gin.Context) {
			c.JSON(http.StatusOK, response.OK(map[string]string{
				"site_name": "OpenFlare Demo",
			}))
		})

		d := v1.Group("/d")
		d.GET("/nodes", func(c *gin.Context) {
			c.JSON(http.StatusOK, response.OK([]map[string]any{
				{"id": 1, "name": "edge-1", "access_token": "secret-node-token"},
			}))
		})
		d.GET("/nodes/page", func(c *gin.Context) {
			c.JSON(http.StatusOK, response.OK(map[string]any{
				"total": 1,
				"results": []map[string]any{
					{"id": 2, "name": "edge-2", "access_token": "secret-page-token"},
				},
			}))
		})
		d.GET("/nodes/:id", func(c *gin.Context) {
			if c.Param("id") == "404" {
				response.AbortNotFound(c, "node not found")
				return
			}
			if c.Param("id") == "badjson" {
				c.Data(http.StatusOK, "application/json; charset=utf-8", []byte(`{"error_msg":"","data":`))
				return
			}
			c.JSON(http.StatusOK, response.OK(map[string]any{
				"id":           3,
				"access_token": "secret-detail-token",
			}))
		})
		d.GET("/proxy-routes", func(c *gin.Context) {
			c.JSON(http.StatusOK, response.OK([]map[string]any{
				{
					"id":                  10,
					"basic_auth_password": "plain-basic-password",
					"site_oidc":           map[string]any{"emails": []string{"admin@example.org"}},
					"custom_header_list": []map[string]any{
						{"key": "Authorization", "value": "Bearer origin-secret"},
						{"key": "X-Api-Key", "value": "api-secret-key"},
						{"key": "X-Custom-Header", "value": "safe-value"},
					},
					"custom_headers": `[{"key":"Cookie","value":"sid=secret"},{"key":"X-Public","value":"ok"}]`,
				},
			}))
		})
		d.GET("/tunnels", func(c *gin.Context) {
			c.JSON(http.StatusOK, response.OK([]map[string]any{
				{"id": 1, "client_proxy_url": "socks5://user:pass@10.0.0.2:1080"},
			}))
		})
		d.GET("/waf/ip-groups", func(c *gin.Context) {
			c.JSON(http.StatusOK, response.OK([]map[string]any{
				{"id": 1, "subscription_url": "https://internal.local/feed?token=abc"},
			}))
		})
		d.GET("/option", func(c *gin.Context) {
			c.JSON(http.StatusOK, response.OK([]map[string]string{
				{"key": "server_address", "value": "https://1.2.3.4:3000"},
				{"key": "automation_public_url", "value": "https://1.2.3.4"},
				{"key": "netintel_data_dir", "value": "/var/lib/netintel"},
				{"key": "edge_trusted_proxy_cidrs", "value": "10.0.0.0/8"},
				{"key": "storage_config", "value": "{}"},
				{"key": "uptime_kuma_url", "value": "http://kuma.internal:3001"},
				{"key": "smtp_host", "value": "smtp.internal"},
				{"key": "agent_discovery_token", "value": "tok-1"},
				{"key": "custom_api_secret", "value": "sec-1"},
				{"key": "admin_password_hint", "value": "pw-1"},
				{"key": "geoip_provider", "value": "mmdb"},
			}))
		})
	})

	// 1. config/public injects demo_mode="true"
	wPub := httptest.NewRecorder()
	r.ServeHTTP(wPub, httptest.NewRequest(http.MethodGet, "/api/v1/config/public", nil))
	require.Equal(t, http.StatusOK, wPub.Code)
	var pubResp struct {
		Data map[string]string `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wPub.Body.Bytes(), &pubResp))
	assert.Equal(t, "true", pubResp.Data["demo_mode"])
	assert.Equal(t, "OpenFlare Demo", pubResp.Data["site_name"])

	// 2. nodes, nodes/page, nodes/:id scrub access_token
	for _, path := range []string{"/api/v1/d/nodes", "/api/v1/d/nodes/page", "/api/v1/d/nodes/3"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, w.Code, path)
		assert.NotContains(t, w.Body.String(), "secret-")
		assert.Contains(t, w.Body.String(), `"access_token":""`)
	}

	// 3. proxy-routes scrub basic_auth_password & sensitive headers
	wProxy := httptest.NewRecorder()
	r.ServeHTTP(wProxy, httptest.NewRequest(http.MethodGet, "/api/v1/d/proxy-routes", nil))
	require.Equal(t, http.StatusOK, wProxy.Code)
	bodyProxy := wProxy.Body.String()
	assert.NotContains(t, bodyProxy, "plain-basic-password")
	assert.NotContains(t, bodyProxy, "admin@example.org")
	assert.NotContains(t, bodyProxy, "origin-secret")
	assert.NotContains(t, bodyProxy, "api-secret-key")
	assert.NotContains(t, bodyProxy, "sid=secret")
	assert.Contains(t, bodyProxy, "safe-value")
	assert.Contains(t, bodyProxy, "ok")
	assert.Contains(t, bodyProxy, redactedHeaderValue)

	// 4. tunnels & waf/ip-groups scrub sensitive URLs
	wTunnel := httptest.NewRecorder()
	r.ServeHTTP(wTunnel, httptest.NewRequest(http.MethodGet, "/api/v1/d/tunnels", nil))
	require.Equal(t, http.StatusOK, wTunnel.Code)
	assert.NotContains(t, wTunnel.Body.String(), "socks5://")

	wIPGroup := httptest.NewRecorder()
	r.ServeHTTP(wIPGroup, httptest.NewRequest(http.MethodGet, "/api/v1/d/waf/ip-groups", nil))
	require.Equal(t, http.StatusOK, wIPGroup.Code)
	assert.NotContains(t, wIPGroup.Body.String(), "internal.local")

	// 5. option drops sensitive keys and retains safe options
	wOpt := httptest.NewRecorder()
	r.ServeHTTP(wOpt, httptest.NewRequest(http.MethodGet, "/api/v1/d/option", nil))
	require.Equal(t, http.StatusOK, wOpt.Code)
	var optResp struct {
		Data []map[string]string `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wOpt.Body.Bytes(), &optResp))
	require.Len(t, optResp.Data, 1)
	assert.Equal(t, "geoip_provider", optResp.Data[0]["key"])

	// 6. AbortNotFound on wrapped route still flows through ErrorHandlerMiddleware cleanly
	w404 := httptest.NewRecorder()
	r.ServeHTTP(w404, httptest.NewRequest(http.MethodGet, "/api/v1/d/nodes/404", nil))
	assert.Equal(t, http.StatusNotFound, w404.Code)

	// 7. Malformed JSON on 200 scrubbing route fails closed with 500
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, httptest.NewRequest(http.MethodGet, "/api/v1/d/nodes/badjson", nil))
	assert.Equal(t, http.StatusInternalServerError, wBad.Code)
	var badResp response.Any
	require.NoError(t, json.Unmarshal(wBad.Body.Bytes(), &badResp))
	assert.Equal(t, internalErrorMessage, badResp.ErrorMsg)
	assert.Nil(t, badResp.Data)

	// 8. DemoMode=false leaves responses untouched
	config.Config.DemoMode = false
	wNormalPub := httptest.NewRecorder()
	r.ServeHTTP(wNormalPub, httptest.NewRequest(http.MethodGet, "/api/v1/config/public", nil))
	require.Equal(t, http.StatusOK, wNormalPub.Code)
	assert.NotContains(t, wNormalPub.Body.String(), "demo_mode")

	wNormalNodes := httptest.NewRecorder()
	r.ServeHTTP(wNormalNodes, httptest.NewRequest(http.MethodGet, "/api/v1/d/nodes", nil))
	require.Equal(t, http.StatusOK, wNormalNodes.Code)
	assert.Contains(t, wNormalNodes.Body.String(), "secret-node-token")
}
