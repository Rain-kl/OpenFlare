// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/i18n"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	errDemoModeReadOnly  = "demo mode is read-only; this action is disabled"
	redactedHeaderValue  = "[redacted]"
	internalErrorMessage = "Internal system error"
	defaultAPIPrefix     = "/api"
)

type demoRouteKey struct {
	method string
	path   string
}

type demoResponseTransform func(body []byte) ([]byte, error)

// demoWhitelistedRoutes is the sole authoritative allowlist active when demo_mode=true.
// A nil transform passes the response straight through without buffering (required for SSE/WS/streams).
var demoWhitelistedRoutes = map[demoRouteKey]demoResponseTransform{
	// Public, session viewer & health
	{http.MethodGet, "/robots.txt"}:           nil,
	{http.MethodGet, "/api/health"}:           nil,
	{http.MethodGet, "/api/geoip"}:            nil,
	{http.MethodGet, "/api/v1/config/public"}: transformDemoPublicConfig,
	{http.MethodGet, "/api/v1/user-info"}:     nil,
	{http.MethodGet, "/api/v1/oauth/user-info"}: nil,
	{http.MethodGet, "/api/v1/user/self"}:     nil,

	// OpenFlare console: dashboard & logs
	{http.MethodGet, "/api/v1/d/dashboard/overview"}:              nil,
	{http.MethodGet, "/api/v1/d/dashboard/overview/events"}:       nil,
	{http.MethodGet, "/api/v1/d/apply-logs"}:                      nil,
	{http.MethodGet, "/api/v1/d/access-logs"}:                     nil,
	{http.MethodGet, "/api/v1/d/access-logs/overview"}:            nil,
	{http.MethodGet, "/api/v1/d/access-logs/folds"}:               nil,
	{http.MethodGet, "/api/v1/d/access-logs/folds/ip-summary"}:    nil,
	{http.MethodGet, "/api/v1/d/access-logs/ip-summary"}:          nil,
	{http.MethodGet, "/api/v1/d/access-logs/ip-summary/trend"}:    nil,
	{http.MethodGet, "/api/v1/d/access-logs/ip-summary/analysis"}: nil,

	// OpenFlare console: business options (filtered)
	{http.MethodGet, "/api/v1/d/option"}: transformDemoOptions,

	// OpenFlare console: nodes, performance & ping tasks
	{http.MethodGet, "/api/v1/d/performance-policies"}:               nil,
	{http.MethodGet, "/api/v1/d/nodes"}:                              transformScrubFields("access_token"),
	{http.MethodGet, "/api/v1/d/nodes/page"}:                         transformScrubFields("access_token"),
	{http.MethodGet, "/api/v1/d/nodes/:id"}:                          transformScrubFields("access_token"),
	{http.MethodGet, "/api/v1/d/nodes/:id/certificate-deliveries"}:   nil,
	{http.MethodGet, "/api/v1/d/nodes/:id/observability"}:            nil,
	{http.MethodGet, "/api/v1/d/nodes/:id/ping-records"}:             nil,
	{http.MethodGet, "/api/v1/d/node-tags"}:                          nil,
	{http.MethodGet, "/api/v1/d/ping-tasks"}:                         nil,

	// OpenFlare console: traffic
	{http.MethodGet, "/api/v1/d/origins"}:           nil,
	{http.MethodGet, "/api/v1/d/origins/:id"}:       nil,
	{http.MethodGet, "/api/v1/d/proxy-routes"}:      transformDemoProxyRoutes,
	{http.MethodGet, "/api/v1/d/proxy-routes/:id"}:  transformDemoProxyRoutes,
	{http.MethodGet, "/api/v1/d/zones"}:             nil,
	{http.MethodGet, "/api/v1/d/zones/:id/overview"}: nil,
	{http.MethodGet, "/api/v1/d/zones/:id/stats"}:   nil,

	// OpenFlare console: security
	{http.MethodGet, "/api/v1/d/waf/ip-groups"}:                   transformScrubFields("subscription_url"),
	{http.MethodGet, "/api/v1/d/waf/ip-groups/:id"}:               transformScrubFields("subscription_url"),
	{http.MethodGet, "/api/v1/d/waf/attack-events"}:               nil,
	{http.MethodGet, "/api/v1/d/waf/attack-logs"}:                 nil,
	{http.MethodGet, "/api/v1/d/waf/attack-groups"}:               nil,
	{http.MethodGet, "/api/v1/d/waf/request-whitelist"}:           nil,
	{http.MethodGet, "/api/v1/d/waf/rule-groups"}:                 nil,
	{http.MethodGet, "/api/v1/d/waf/rule-groups/:id"}:             nil,
	{http.MethodGet, "/api/v1/d/waf/rule-groups/:id/sites"}:       nil,
	{http.MethodGet, "/api/v1/d/waf/sites/:route_id/rule-groups"}: nil,
	{http.MethodGet, "/api/v1/d/pow/policies"}:                    nil,

	// OpenFlare console: TLS & DNS accounts (never private key content)
	{http.MethodGet, "/api/v1/d/tls-certificates"}:     nil,
	{http.MethodGet, "/api/v1/d/tls-certificates/:id"}: nil,
	{http.MethodGet, "/api/v1/d/dns-accounts"}:         nil,

	// OpenFlare console: Cloudflare pointing
	{http.MethodGet, "/api/v1/d/cloudflare/connection"}:        nil,
	{http.MethodGet, "/api/v1/d/cloudflare/overview"}:          nil,
	{http.MethodGet, "/api/v1/d/cloudflare/domains/available"}: nil,
	{http.MethodGet, "/api/v1/d/cloudflare/groups"}:            nil,
	{http.MethodGet, "/api/v1/d/cloudflare/groups/:id"}:        nil,
	{http.MethodGet, "/api/v1/d/cloudflare/groups/:id/members"}: nil,

	// OpenFlare console: SmartDNS (no settings/discovery-token)
	{http.MethodGet, "/api/v1/d/smartdns/overview"}:     nil,
	{http.MethodGet, "/api/v1/d/smartdns/instances"}:    nil,
	{http.MethodGet, "/api/v1/d/smartdns/policies"}:     nil,
	{http.MethodGet, "/api/v1/d/smartdns/policies/:id"}: nil,

	// OpenFlare console: Pages, Compute & Tunnels
	{http.MethodGet, "/api/v1/d/pages"}:                                   nil,
	{http.MethodGet, "/api/v1/d/pages/:id"}:                               nil,
	{http.MethodGet, "/api/v1/d/pages/:id/deployments"}:                   nil,
	{http.MethodGet, "/api/v1/d/pages/deployments/:deployment_id/files"}:  nil,
	{http.MethodGet, "/api/v1/d/compute"}:                                 nil,
	{http.MethodGet, "/api/v1/d/compute/:id"}:                             nil,
	{http.MethodGet, "/api/v1/d/compute/:id/metrics"}:                     nil,
	{http.MethodGet, "/api/v1/d/compute/:id/deployments"}:                 nil,
	{http.MethodGet, "/api/v1/d/compute/:id/deployments/:deployment_id"}:  nil,
	{http.MethodGet, "/api/v1/d/tunnels"}:                                 transformScrubFields("client_proxy_url"),
	{http.MethodGet, "/api/v1/d/tunnels/topology"}:                        transformScrubFields("client_proxy_url"),
	{http.MethodGet, "/api/v1/d/tunnels/:id"}:                             transformScrubFields("client_proxy_url"),

	// OpenFlare console: passive network tools (no active probes or outbound lookups)
	{http.MethodGet, "/api/v1/d/network-tools/topology"}:           nil,
	{http.MethodGet, "/api/v1/d/network-tools/topology/events"}:    nil,
	{http.MethodGet, "/api/v1/d/network-tools/traceroute/history"}: nil,
	{http.MethodGet, "/api/v1/d/network-tools/quality-matrix"}:     nil,
	{http.MethodGet, "/api/v1/d/network-tools/probe-targets"}:      nil,

	// Pre-registered agent / compute / tunnel / dns-agent protocol routes (per-node token authenticated;
	// self-registration and exec/result remain blocked).
	{http.MethodGet, "/api/v1/agent/ws"}:                                                                  nil,
	{http.MethodGet, "/api/v1/agent/config/pull"}:                                                         nil,
	{http.MethodPost, "/api/v1/agent/tls/keys"}:                                                           nil,
	{http.MethodPost, "/api/v1/agent/nodes/heartbeat"}:                                                    nil,
	{http.MethodGet, "/api/v1/agent/pages/projects/:project_id/latest/hash"}:                              nil,
	{http.MethodGet, "/api/v1/agent/pages/projects/:project_id/latest/package"}:                           nil,
	{http.MethodGet, "/api/v1/agent/pages/projects/:project_id/deployments/:deployment_id/ofpd"}:          nil,
	{http.MethodPost, "/api/v1/agent/pages/projects/:project_id/deployments/:deployment_id/ofpd/seed-lease"}: nil,
	{http.MethodPost, "/api/v1/agent/apply-logs"}:                                                         nil,
	{http.MethodPost, "/api/v1/agent/ping/result"}:                                                        nil,
	{http.MethodPost, "/api/v1/agent/net-probe/result"}:                                                   nil,
	{http.MethodPost, "/api/v1/agent/compute/heartbeat"}:                                                  nil,
	{http.MethodGet, "/api/v1/agent/compute/assignments"}:                                                 nil,
	{http.MethodPost, "/api/v1/agent/compute/runtime-logs"}:                                               nil,
	{http.MethodPost, "/api/v1/agent/compute/relays/negotiate"}:                                           nil,
	{http.MethodGet, "/api/v1/agent/compute/projects/:project_id/deployments/:deployment_id/package"}:     nil,
	{http.MethodPost, "/api/v1/agent/compute/projects/:project_id/deployments/:deployment_id/claim"}:      nil,
	{http.MethodPost, "/api/v1/agent/compute/projects/:project_id/deployments/:deployment_id/readiness"}:  nil,
	{http.MethodPost, "/api/v1/tunnel/heartbeat"}:                                                         nil,
	{http.MethodGet, "/api/v1/tunnel/config"}:                                                             nil,
	{http.MethodPost, "/api/v1/tunnel/attachments"}:                                                       nil,
	{http.MethodGet, "/api/v1/tunnel/ws"}:                                                                 nil,
	{http.MethodPost, "/api/v1/dns-agent/heartbeat"}:                                                      nil,
	{http.MethodGet, "/api/v1/dns-agent/snapshot"}:                                                        nil,
	{http.MethodGet, "/api/v1/dns-agent/ws"}:                                                              nil,
}

func demoModeMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if config.Config == nil || !config.Config.DemoMode {
			c.Next()
			return
		}

		fullPath := c.FullPath()
		if fullPath == "" {
			if (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) && !isBlockedUnmatchedPath(c.Request.URL.Path) {
				c.Next()
				return
			}
			response.AbortForbidden(c, errDemoModeReadOnly)
			return
		}

		canonicalPath := normalizeCanonicalPath(fullPath)
		transform, allowed := demoWhitelistedRoutes[demoRouteKey{
			method: c.Request.Method,
			path:   canonicalPath,
		}]
		if !allowed {
			response.AbortForbidden(c, errDemoModeReadOnly)
			return
		}

		if transform == nil {
			c.Next()
			return
		}

		origWriter := c.Writer
		rw := newDemoResponseWriter(origWriter)
		c.Writer = rw
		defer func() {
			c.Writer = origWriter
		}()

		c.Next()

		c.Writer = origWriter
		if !rw.Written() {
			return
		}

		status := rw.status
		if status == 0 {
			status = http.StatusOK
		}
		origWriter.Header().Del("Content-Length")

		if status == http.StatusOK && isJSONContentType(origWriter.Header().Get("Content-Type")) {
			transformed, err := transform(rw.body.Bytes())
			if err != nil {
				logger.ErrorF(c.Request.Context(), "[DemoMode] response transform failed for %s %s: %v", c.Request.Method, canonicalPath, err)
				writeDemoTransformFailure(c, origWriter)
				return
			}
			origWriter.WriteHeader(status)
			_, _ = origWriter.Write(transformed)
			return
		}

		origWriter.WriteHeader(status)
		if rw.body.Len() > 0 {
			_, _ = origWriter.Write(rw.body.Bytes())
		}
	}
}

func configuredAPIPrefix() string {
	if config.Config == nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(config.Config.App.APIPrefix), "/")
}

func normalizeCanonicalPath(fullPath string) string {
	path := fullPath
	if len(path) > 1 {
		path = strings.TrimRight(path, "/")
		if path == "" {
			path = "/"
		}
	}
	apiPrefix := configuredAPIPrefix()
	if apiPrefix == "" || apiPrefix == defaultAPIPrefix {
		return path
	}
	if path == apiPrefix {
		return defaultAPIPrefix
	}
	if strings.HasPrefix(path, apiPrefix+"/") {
		return defaultAPIPrefix + strings.TrimPrefix(path, apiPrefix)
	}
	return path
}

func isBlockedUnmatchedPath(reqPath string) bool {
	if apiPrefix := configuredAPIPrefix(); apiPrefix != "" && (reqPath == apiPrefix || strings.HasPrefix(reqPath, apiPrefix+"/")) {
		return true
	}
	for _, prefix := range []string{defaultAPIPrefix, "/f", "/mcp", "/oauth", "/.well-known", "/automation", "/metrics", "/readyz"} {
		if reqPath == prefix || strings.HasPrefix(reqPath, prefix+"/") {
			return true
		}
	}
	return false
}

func isJSONContentType(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "application/json")
}

func writeDemoTransformFailure(c *gin.Context, w gin.ResponseWriter) {
	payload, err := json.Marshal(response.Err(i18n.Translate(response.Locale(c), internalErrorMessage)))
	if err != nil {
		payload = []byte(`{"error_msg":"Internal system error","data":null}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write(payload)
}

type demoResponseWriter struct {
	gin.ResponseWriter
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func newDemoResponseWriter(w gin.ResponseWriter) *demoResponseWriter {
	return &demoResponseWriter{ResponseWriter: w}
}

func (w *demoResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
}

func (w *demoResponseWriter) WriteHeaderNow() {
	if !w.wroteHeader {
		if w.status == 0 {
			w.status = http.StatusOK
		}
		w.wroteHeader = true
	}
}

func (w *demoResponseWriter) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.body.Write(data)
}

func (w *demoResponseWriter) WriteString(s string) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.body.WriteString(s)
}

func (w *demoResponseWriter) Status() int {
	if w.wroteHeader {
		return w.status
	}
	return w.ResponseWriter.Status()
}

func (w *demoResponseWriter) Written() bool {
	return w.wroteHeader || w.body.Len() > 0
}

func (w *demoResponseWriter) Size() int {
	if w.Written() {
		return w.body.Len()
	}
	return w.ResponseWriter.Size()
}

func (w *demoResponseWriter) Flush() {}

func transformJSONEnvelope(body []byte, fn func(envelope map[string]any) error) ([]byte, error) {
	var envelope map[string]any
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	if err := fn(envelope); err != nil {
		return nil, err
	}
	return json.Marshal(envelope)
}

func transformDemoPublicConfig(body []byte) ([]byte, error) {
	return transformJSONEnvelope(body, func(envelope map[string]any) error {
		dataMap, ok := envelope["data"].(map[string]any)
		if !ok || dataMap == nil {
			dataMap = map[string]any{}
		}
		dataMap["demo_mode"] = "true"
		envelope["data"] = dataMap
		return nil
	})
}

func transformDemoOptions(body []byte) ([]byte, error) {
	return transformJSONEnvelope(body, func(envelope map[string]any) error {
		items, ok := envelope["data"].([]any)
		if !ok {
			return nil
		}
		filtered := make([]any, 0, len(items))
		for _, item := range items {
			obj, isObj := item.(map[string]any)
			if !isObj {
				continue
			}
			key, _ := obj["key"].(string)
			if isSensitiveDemoOptionKey(key) {
				continue
			}
			filtered = append(filtered, item)
		}
		envelope["data"] = filtered
		return nil
	})
}

func isSensitiveDemoOptionKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	switch normalized {
	case "server_address",
		"automation_public_url",
		"netintel_data_dir",
		"openresty_resolvers",
		"edge_trusted_proxy_cidrs",
		"openresty_trusted_proxy_cidrs",
		"storage_config":
		return true
	}
	if strings.HasPrefix(normalized, "uptime_kuma_") || strings.HasPrefix(normalized, "smtp_") {
		return true
	}
	for _, needle := range []string{"token", "secret", "password"} {
		if strings.Contains(normalized, needle) {
			return true
		}
	}
	return false
}

func transformScrubFields(fields ...string) demoResponseTransform {
	targets := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		targets[f] = struct{}{}
	}
	return func(body []byte) ([]byte, error) {
		return transformJSONEnvelope(body, func(envelope map[string]any) error {
			scrubFieldsRecursive(envelope["data"], targets)
			return nil
		})
	}
}

func scrubFieldsRecursive(node any, targets map[string]struct{}) {
	switch v := node.(type) {
	case map[string]any:
		for k, val := range v {
			if _, match := targets[k]; match {
				v[k] = ""
				continue
			}
			scrubFieldsRecursive(val, targets)
		}
	case []any:
		for _, item := range v {
			scrubFieldsRecursive(item, targets)
		}
	}
}

func transformDemoProxyRoutes(body []byte) ([]byte, error) {
	targets := map[string]struct{}{"basic_auth_password": {}}
	return transformJSONEnvelope(body, func(envelope map[string]any) error {
		data := envelope["data"]
		scrubFieldsRecursive(data, targets)
		scrubProxyRouteHeadersRecursive(data)
		return nil
	})
}

func scrubRawCustomHeaders(rawStr string) string {
	var parsed any
	if err := json.Unmarshal([]byte(rawStr), &parsed); err != nil {
		return ""
	}
	scrubHeaderValueCollection(parsed)
	encoded, err := json.Marshal(parsed)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func scrubProxyRouteHeadersRecursive(node any) {
	switch v := node.(type) {
	case map[string]any:
		if listVal, ok := v["custom_header_list"]; ok {
			scrubHeaderValueCollection(listVal)
		}
		if rawStr, ok := v["custom_headers"].(string); ok && strings.TrimSpace(rawStr) != "" {
			v["custom_headers"] = scrubRawCustomHeaders(rawStr)
		}
		for k, val := range v {
			if k == "custom_header_list" || k == "custom_headers" {
				continue
			}
			scrubProxyRouteHeadersRecursive(val)
		}
	case []any:
		for _, item := range v {
			scrubProxyRouteHeadersRecursive(item)
		}
	}
}

func scrubHeaderValueCollection(node any) {
	switch v := node.(type) {
	case []any:
		for _, item := range v {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			headerName, _ := obj["key"].(string)
			if headerName == "" {
				headerName, _ = obj["name"].(string)
			}
			if isSensitiveHeaderName(headerName) {
				obj["value"] = redactedHeaderValue
			}
		}
	case map[string]any:
		for headerName := range v {
			if isSensitiveHeaderName(headerName) {
				v[headerName] = redactedHeaderValue
			}
		}
	}
}

func isSensitiveHeaderName(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if normalized == "" {
		return false
	}
	for _, needle := range []string{
		"authorization",
		"proxy-authorization",
		"cookie",
		"set-cookie",
		"token",
		"secret",
		"password",
		"api-key",
		"apikey",
		"key",
	} {
		if strings.Contains(normalized, needle) {
			return true
		}
	}
	return false
}
