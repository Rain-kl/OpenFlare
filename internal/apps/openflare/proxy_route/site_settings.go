// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// SettingsPatch changes only fields explicitly supplied by the caller.
type SettingsPatch struct {
	// Whether the site serves traffic.
	Enabled *bool `json:"enabled,omitempty"`
	// Whether the site serves HTTPS. Each bound domain needs a covering certificate.
	EnableHTTPS *bool `json:"enable_https,omitempty"`
	// Whether HTTP/2 is enabled on the HTTPS listener.
	EnableHTTP2 *bool `json:"enable_http2,omitempty"`
	// Whether to redirect HTTP to HTTPS; requires HTTPS.
	RedirectHTTP *bool `json:"redirect_http,omitempty"`
	// Whether edge caching is enabled.
	CacheEnabled *bool `json:"cache_enabled,omitempty"`
	// Cache policy: static, all, suffix, path_prefix, or path_exact.
	CachePolicy *string `json:"cache_policy,omitempty" enums:"static,all,suffix,path_prefix,path_exact"`
	// Replace custom cache rules; an empty array clears the rules when permitted by the cache policy.
	CacheRules *[]string `json:"cache_rules,omitempty"`
	// Cache sharing scope: origin_explicit, public_paths, or edge_protected.
	CacheShareScope *string `json:"cache_share_scope,omitempty" enums:"origin_explicit,public_paths,edge_protected"`
	// Replace public resource path prefixes used by the public_paths share scope.
	CachePublicPaths *[]string `json:"cache_public_paths,omitempty"`
	// Replace excluded cache path prefixes that always bypass reads and writes.
	CacheExcludePaths *[]string `json:"cache_exclude_paths,omitempty"`
	// Replace custom response headers; an empty array clears them.
	CustomHeaders *[]CustomHeaderInput `json:"custom_headers,omitempty"`
	// Update site-specific connection, bandwidth, and request limits. Omitted limits are preserved.
	Limits *SiteLimitsPatch `json:"limits,omitempty"`
}

// SiteLimitsPatch changes per-site connection, bandwidth, or request limits.
type SiteLimitsPatch struct {
	// Zero inherits the default. Minus one disables the limit.
	Connections *int `json:"limit_conn_per_server,omitempty" minimum:"-1"`
	// Zero inherits the default. Minus one disables the limit.
	ConnectionsPerIP *int `json:"limit_conn_per_ip,omitempty" minimum:"-1"`
	// Response rate, such as 512k or 2m. Empty inherits. Minus one disables.
	Rate *string `json:"limit_rate,omitempty"`
	// Request rate per IP, such as 10r/s or 100r/m. Empty inherits. Minus one disables.
	RequestsPerIP *string `json:"limit_req_per_ip,omitempty"`
}

// SiteAuthInput changes authentication without exposing or rewriting other settings.
type SiteAuthInput struct {
	Mode     string
	Username *string
	Password *string
	TTLHours *int
}

// ErrInvalidSiteSettings classifies validation errors safe to return to operators.
var ErrInvalidSiteSettings = errors.New("invalid site settings")

func invalidSiteSettings(err error) error { return fmt.Errorf("%w: %s", ErrInvalidSiteSettings, err) }

// PatchSettings validates a partial settings update against the locked site.
func PatchSettings(ctx context.Context, id uint, patch SettingsPatch) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		route, err := cpsite.LockRoute(txCtx, id)
		if err != nil {
			return err
		}
		fields, err := applySettingsPatch(txCtx, route, patch)
		if err != nil {
			return err
		}
		if len(fields) == 0 {
			return invalidSiteSettings(errors.New("supply at least one setting to update"))
		}
		return cpsite.UpdateProxyRouteFields(txCtx, route, fields)
	})
}

func applySettingsPatch(ctx context.Context, route *cpsite.ProxyRoute, patch SettingsPatch) ([]string, error) {
	var fields []string
	setBool := func(name string, dst *bool, input *bool) {
		if input != nil {
			*dst = *input
			fields = append(fields, name)
		}
	}
	setBool("Enabled", &route.Enabled, patch.Enabled)
	setBool("EnableHTTPS", &route.EnableHTTPS, patch.EnableHTTPS)
	setBool("EnableHTTP2", &route.EnableHTTP2, patch.EnableHTTP2)
	setBool("RedirectHTTP", &route.RedirectHTTP, patch.RedirectHTTP)
	if err := validateSettingsTLS(ctx, route, patch.EnableHTTPS); err != nil {
		return nil, err
	}
	if patch.CacheEnabled != nil || patch.CachePolicy != nil || patch.CacheRules != nil ||
		patch.CacheShareScope != nil || patch.CachePublicPaths != nil || patch.CacheExcludePaths != nil {
		if err := applyCachePatch(route, patch); err != nil {
			return nil, err
		}
		fields = append(fields, "CacheEnabled", "CachePolicy", "CacheRules", "CacheShareScope", "CachePublicPaths", "CacheExcludePaths")
	}
	if patch.CustomHeaders != nil {
		headers, err := normalizeCustomHeaders(*patch.CustomHeaders)
		if err != nil {
			return nil, invalidSiteSettings(err)
		}
		raw, err := json.Marshal(headers)
		if err != nil {
			return nil, err
		}
		route.CustomHeaders = string(raw)
		fields = append(fields, "CustomHeaders")
	}
	if patch.Limits != nil {
		limits, err := applySiteLimits(route, *patch.Limits)
		if err != nil {
			return nil, invalidSiteSettings(err)
		}
		fields = append(fields, limits...)
	}
	return fields, nil
}

func validateSettingsTLS(ctx context.Context, route *cpsite.ProxyRoute, https *bool) error {
	if !route.EnableHTTPS && (route.SiteAuthTTLHours > 0 || route.SiteOIDCSourceID != 0) {
		return invalidSiteSettings(errors.New(errProxyRouteSiteAuthHTTPS))
	}
	if !route.EnableHTTPS && route.RedirectHTTP {
		return invalidSiteSettings(errors.New(errProxyRouteRedirectHTTP))
	}
	if https == nil || !*https {
		return nil
	}
	domains, err := cpsite.ListZoneDomainsByRouteID(ctx, route.ID)
	if err != nil {
		return err
	}
	if len(domains) == 0 {
		return invalidSiteSettings(errors.New(errProxyRouteZoneDomainsRequired))
	}
	if err := validateBoundCertificates(domains, func(id uint) (*cpcert.TLSCertificate, error) {
		return cpcert.GetCertificateByID(ctx, id)
	}); err != nil {
		var apiErr *apiError
		if errors.As(err, &apiErr) {
			return invalidSiteSettings(err)
		}
		return err
	}
	return nil
}

func applyCachePatch(route *cpsite.ProxyRoute, patch SettingsPatch) error {
	if patch.CacheEnabled != nil {
		route.CacheEnabled = *patch.CacheEnabled
	}
	if patch.CachePolicy != nil {
		route.CachePolicy = *patch.CachePolicy
	}
	if patch.CacheShareScope != nil {
		route.CacheShareScope = *patch.CacheShareScope
	}
	rules, err := decodeStoredCacheRules(route.CacheRules)
	if err != nil && patch.CacheRules == nil {
		return err
	}
	if patch.CacheRules != nil {
		rules = *patch.CacheRules
	}
	publicPaths, err := decodeStoredCachePublicPaths(route.CachePublicPaths)
	if err != nil && patch.CachePublicPaths == nil {
		return err
	}
	if patch.CachePublicPaths != nil {
		publicPaths = *patch.CachePublicPaths
	}
	excludePaths, err := decodeStoredCacheExcludePaths(route.CacheExcludePaths)
	if err != nil && patch.CacheExcludePaths == nil {
		return err
	}
	if patch.CacheExcludePaths != nil {
		excludePaths = *patch.CacheExcludePaths
	}
	rules, err = normalizeCacheRules(route.CacheEnabled, route.CachePolicy, rules)
	if err != nil {
		return invalidSiteSettings(err)
	}
	scope, err := normalizeCacheShareScope(route.CacheEnabled, route.CacheShareScope)
	if err != nil {
		return invalidSiteSettings(err)
	}
	publicPaths, err = normalizeCachePublicPaths(route.CacheEnabled, scope, publicPaths)
	if err != nil {
		return invalidSiteSettings(err)
	}
	excludePaths, err = normalizeCacheExcludePaths(route.CacheEnabled, excludePaths)
	if err != nil {
		return invalidSiteSettings(err)
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	rawPublic, err := json.Marshal(publicPaths)
	if err != nil {
		return err
	}
	rawExclude, err := json.Marshal(excludePaths)
	if err != nil {
		return err
	}
	route.CacheRules = string(raw)
	route.CachePublicPaths = string(rawPublic)
	route.CacheExcludePaths = string(rawExclude)
	route.CachePolicy = normalizeCachePolicy(route.CacheEnabled, route.CachePolicy)
	route.CacheShareScope = scope
	return nil
}

func applySiteLimits(route *cpsite.ProxyRoute, limits SiteLimitsPatch) ([]string, error) {
	var fields []string
	for _, limit := range []struct {
		field, label string
		dst, input   *int
	}{
		{"LimitConnPerServer", "limit_conn_per_server", &route.LimitConnPerServer, limits.Connections},
		{"LimitConnPerIP", "limit_conn_per_ip", &route.LimitConnPerIP, limits.ConnectionsPerIP},
	} {
		if limit.input == nil {
			continue
		}
		value, err := normalizeProxyRouteLimitConnValue(*limit.input, limit.label)
		if err != nil {
			return nil, err
		}
		*limit.dst = value
		fields = append(fields, limit.field)
	}
	for _, limit := range []struct {
		field      string
		dst, input *string
		normalize  func(string) (string, error)
	}{
		{"LimitRate", &route.LimitRate, limits.Rate, normalizeProxyRouteLimitRate},
		{"LimitReqPerIP", &route.LimitReqPerIP, limits.RequestsPerIP, normalizeProxyRouteLimitReqPerIP},
	} {
		if limit.input == nil {
			continue
		}
		value, err := limit.normalize(*limit.input)
		if err != nil {
			return nil, err
		}
		*limit.dst = value
		fields = append(fields, limit.field)
	}
	return fields, nil
}

// SetSiteAuth updates only the authentication fields of an existing site.
func SetSiteAuth(ctx context.Context, id uint, auth SiteAuthInput) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		route, err := cpsite.LockRoute(txCtx, id)
		if err != nil {
			return err
		}
		if route.SiteOIDCSourceID != 0 {
			return invalidSiteSettings(errors.New(errProxyRouteOIDCConsole))
		}
		if err := applySiteAuth(txCtx, route, auth); err != nil {
			return invalidSiteSettings(err)
		}
		fields := []string{"BasicAuthEnabled", "BasicAuthUsername", "BasicAuthPassword", "SiteAuthTTLHours", "SiteAuthKey"}
		return cpsite.UpdateProxyRouteFields(txCtx, route, fields)
	})
}

func applySiteAuth(ctx context.Context, route *cpsite.ProxyRoute, auth SiteAuthInput) error {
	ttl := 0
	input := Input{EnableHTTPS: route.EnableHTTPS, SiteAuthTTLHours: &ttl}
	switch auth.Mode {
	case "off":
		if auth.Username != nil || auth.Password != nil || auth.TTLHours != nil {
			return errors.New("off mode does not accept credentials or a session TTL")
		}
	case "basic":
		if auth.TTLHours != nil {
			return errors.New("session TTL is only supported in site mode")
		}
		input.BasicAuthEnabled = true
	case "site":
		ttl = route.SiteAuthTTLHours
		if auth.TTLHours != nil {
			ttl = *auth.TTLHours
		}
		if ttl <= 0 {
			return errors.New("site mode requires a positive session TTL")
		}
	default:
		return errors.New("authentication mode must be off, basic, or site")
	}
	if auth.Mode != "off" {
		if err := setSiteAuthCredentials(route, auth, &input); err != nil {
			return err
		}
	}
	if err := applyProxyRouteAuth(ctx, route, &input); err != nil {
		return err
	}
	route.BasicAuthEnabled = input.BasicAuthEnabled
	route.BasicAuthUsername, route.BasicAuthPassword = input.BasicAuthUsername, input.BasicAuthPassword
	return nil
}

func setSiteAuthCredentials(route *cpsite.ProxyRoute, auth SiteAuthInput, input *Input) error {
	if route.BasicAuthEnabled || route.SiteAuthTTLHours > 0 {
		input.BasicAuthUsername, input.BasicAuthPassword = route.BasicAuthUsername, route.BasicAuthPassword
	}
	if auth.Username != nil {
		input.BasicAuthUsername = *auth.Username
	}
	if auth.Password != nil {
		input.BasicAuthPassword = *auth.Password
	}
	if strings.ContainsAny(input.BasicAuthUsername, "\x00\r\n") || strings.ContainsAny(input.BasicAuthPassword, "\x00\r\n") ||
		(input.BasicAuthEnabled && strings.Contains(input.BasicAuthUsername, ":")) {
		return errors.New("invalid authentication credentials")
	}
	return nil
}
