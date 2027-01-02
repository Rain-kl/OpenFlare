// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/pow"
	oftls "github.com/Rain-kl/OpenFlare/internal/apps/openflare/tls"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/waf"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

type snapshotRoute struct {
	ID                   uint                           `json:"id,omitempty"`
	SiteName             string                         `json:"site_name,omitempty"`
	Domains              []string                       `json:"domains,omitempty"`
	OriginURL            string                         `json:"origin_url"`
	OriginHost           string                         `json:"origin_host,omitempty"`
	Upstreams            []string                       `json:"upstreams,omitempty"`
	Enabled              bool                           `json:"enabled"`
	EnableHTTPS          bool                           `json:"enable_https"`
	EnableHTTP2          bool                           `json:"enable_http2"`
	DomainCertIDs        []uint                         `json:"domain_cert_ids,omitempty"`
	RedirectHTTP         bool                           `json:"redirect_http"`
	LimitConnPerServer   int                            `json:"limit_conn_per_server,omitempty"`
	LimitConnPerIP       int                            `json:"limit_conn_per_ip,omitempty"`
	LimitRate            string                         `json:"limit_rate,omitempty"`
	LimitReqPerIP        string                         `json:"limit_req_per_ip,omitempty"`
	Performance          json.RawMessage                `json:"performance,omitempty"`
	CacheEnabled         bool                           `json:"cache_enabled"`
	CachePolicy          string                         `json:"cache_policy,omitempty"`
	CacheRules           []string                       `json:"cache_rules,omitempty"`
	CacheShareScope      string                         `json:"cache_share_scope,omitempty"`
	CachePublicPaths     []string                       `json:"cache_public_paths,omitempty"`
	CacheExcludePaths    []string                       `json:"cache_exclude_paths,omitempty"`
	CachePurgeHistory    []protocol.CachePurgeCommand   `json:"cache_purge_history,omitempty"`
	CachePurgeGeneration uint64                         `json:"cache_purge_generation,omitempty"`
	CacheAdvanced        *edgeconfig.RouteCacheAdvanced `json:"cache_advanced,omitempty"`
	CustomHeaders        []edgeconfig.CustomHeader      `json:"custom_headers,omitempty"`
	PoWEnabled           bool                           `json:"pow_enabled,omitempty"`
	PoWConfig            *edgeconfig.PoWConfig          `json:"pow_config,omitempty"`
	BasicAuthEnabled     bool                           `json:"basic_auth_enabled,omitempty"`
	BasicAuthUsername    string                         `json:"basic_auth_username,omitempty"`
	BasicAuthPassword    string                         `json:"basic_auth_password,omitempty"`
	SiteAuthTTLHours     int                            `json:"site_auth_ttl_hours,omitempty"`
	SiteAuthKey          string                         `json:"site_auth_key,omitempty"`
	SiteOIDCURL          string                         `json:"site_oidc_url,omitempty"`
	UpstreamType         string                         `json:"upstream_type,omitempty"`
	TunnelID             *uint                          `json:"tunnel_id,omitempty"`
	TunnelTargetAddr     string                         `json:"tunnel_target_addr,omitempty"`
	TunnelTargetProto    string                         `json:"tunnel_target_protocol,omitempty"`
	PagesProjectID       *uint                          `json:"pages_project_id,omitempty"`
	ComputeRegionID      uint                           `json:"compute_region_id,omitempty"`
	ComputeProjectID     *uint                          `json:"compute_project_id,omitempty"`
	PagesDeployment      *edgeconfig.PagesDeployment    `json:"pages_deployment,omitempty"`
}

type edgeSettingsSnapshot = edgeconfig.ConfigSnapshot

type snapshotDocument struct {
	Routes       []snapshotRoute          `json:"routes"`
	EdgeSettings edgeSettingsSnapshot     `json:"edge_config"`
	WAF          waf.CompiledSiteSnapshot `json:"waf"`
}

func buildCurrentConfigBundle(ctx context.Context) (*configBundle, error) {
	routes, err := site.ListSnapshotRoutes(ctx)
	if err != nil {
		return nil, err
	}
	snapshotRoutes, err := buildSnapshotRoutes(ctx, routes)
	if err != nil {
		return nil, err
	}
	if err := attachSnapshotPoWPolicies(ctx, snapshotRoutes); err != nil {
		return nil, err
	}
	wafSnapshot, err := buildSnapshotWAFDocument(ctx, snapshotRoutes)
	if err != nil {
		return nil, err
	}
	edgeSettings, err := buildEdgeSettingsSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return renderSnapshotConfig(ctx, snapshotDocument{
		Routes:       snapshotRoutes,
		EdgeSettings: edgeSettings,
		WAF:          wafSnapshot,
	})
}

func siteOIDCEntryURL(ctx context.Context) (string, error) {
	values, err := settings.PrimaryValues(ctx, []string{model.ConfigKeyServerAddress})
	if err != nil {
		return "", err
	}
	origin, err := edgeconfig.SiteOIDCOrigin(values[model.ConfigKeyServerAddress])
	if err != nil {
		return "", err
	}
	return origin + config.Config.App.APIPrefix + "/v1/site-auth", nil
}

func buildSnapshotRoutes(ctx context.Context, routes []site.SnapshotRoute) ([]snapshotRoute, error) {
	items := make([]snapshotRoute, 0, len(routes))
	var oidcURL string
	for _, route := range routes {
		zoneDomains := route.Domains
		if len(zoneDomains) == 0 {
			continue
		}
		domains := make([]string, 0, len(zoneDomains))
		domainCertIDs := make([]uint, 0, len(zoneDomains))
		for _, zoneDomain := range zoneDomains {
			domains = append(domains, zoneDomain.Domain)
			if zoneDomain.CertID == nil {
				domainCertIDs = append(domainCertIDs, 0)
				continue
			}
			domainCertIDs = append(domainCertIDs, *zoneDomain.CertID)
		}
		customHeaders, err := edgeconfig.DecodeStoredCustomHeaders(route.CustomHeaders)
		if err != nil {
			return nil, fmt.Errorf("invalid custom request headers for route %s", route.SiteName)
		}
		upstreamType := edgeconfig.NormalizeUpstreamType(route.UpstreamType)
		originURL := route.OriginURL
		upstreams := []string{}
		var tunnelID *uint
		var tunnelTargetAddr string
		var tunnelTargetProtocol string
		var pagesProjectID *uint
		var computeProjectID *uint
		var pagesDeployment *edgeconfig.PagesDeployment
		switch upstreamType {
		case edgeconfig.UpstreamTypeTunnel:
			originURL = ""
			tunnelID = route.TunnelID
			tunnelTargetAddr = strings.TrimSpace(route.TunnelTargetAddr)
			tunnelTargetProtocol = edgeconfig.NormalizeTunnelTargetProtocol(route.TunnelTargetProtocol)
		case edgeconfig.UpstreamTypeCompute:
			if route.ComputeProjectID == nil || *route.ComputeProjectID == 0 {
				return nil, fmt.Errorf("missing compute project for route %s", route.SiteName)
			}
			computeProjectID = route.ComputeProjectID
			originURL = ""
		case edgeconfig.UpstreamTypePages:
			originURL, upstreams, pagesProjectID, pagesDeployment, err = buildPagesRouteSnapshot(ctx, route)
			if err != nil {
				return nil, err
			}
		default:
			upstreams, err = edgeconfig.DecodeStoredUpstreams(route.Upstreams, route.OriginURL)
			if err != nil {
				return nil, fmt.Errorf("invalid upstream configuration for route %s", route.SiteName)
			}
		}
		cacheRules, err := edgeconfig.DecodeStoredCacheRules(route.CacheRules)
		if err != nil {
			return nil, fmt.Errorf("invalid cache rules for route %s", route.SiteName)
		}
		var cacheShareScope string
		var cachePublicPaths []string
		var cacheExcludePaths []string
		if route.CacheEnabled {
			cacheShareScope = edgeconfig.NormalizeCacheShareScope(route.CacheShareScope)
			cachePublicPaths, err = edgeconfig.DecodeStoredCachePublicPaths(route.CachePublicPaths)
			if err != nil {
				return nil, fmt.Errorf("invalid cache public paths for route %s", route.SiteName)
			}
			cacheExcludePaths, err = edgeconfig.DecodeStoredCacheExcludePaths(route.CacheExcludePaths)
			if err != nil {
				return nil, fmt.Errorf("invalid cache exclude paths for route %s", route.SiteName)
			}
			if cacheShareScope == edgeconfig.CacheShareScopeOriginExplicit {
				cacheShareScope = ""
			}
		}
		var purgeHistory []protocol.CachePurgeCommand
		if route.CachePurgeGeneration > 0 {
			if err := json.Unmarshal([]byte(route.CachePurgeHistory), &purgeHistory); err != nil {
				return nil, fmt.Errorf("invalid cache purge history for route %d", route.ID)
			}
		}
		advanced, err := edgeconfig.DecodeStoredRouteCacheAdvanced(route.CacheAdvancedJSON)
		if err != nil {
			return nil, fmt.Errorf("route %d: %w", route.ID, err)
		}
		cacheAdvanced := edgeconfig.EffectiveRouteCacheAdvanced(route.CacheEnabled, advanced)
		var siteOIDCURL string
		if route.SiteOIDCSourceID != 0 {
			if oidcURL == "" {
				oidcURL, err = siteOIDCEntryURL(ctx)
				if err != nil {
					return nil, err
				}
			}
			siteOIDCURL = oidcURL
		}
		items = append(items, snapshotRoute{
			ID:                   route.ID,
			SiteName:             route.SiteName,
			Domains:              domains,
			OriginURL:            originURL,
			OriginHost:           route.OriginHost,
			Upstreams:            upstreams,
			Enabled:              route.Enabled,
			EnableHTTPS:          route.EnableHTTPS,
			EnableHTTP2:          route.EnableHTTP2,
			DomainCertIDs:        domainCertIDs,
			RedirectHTTP:         route.RedirectHTTP,
			LimitConnPerServer:   route.LimitConnPerServer,
			LimitConnPerIP:       route.LimitConnPerIP,
			LimitRate:            route.LimitRate,
			LimitReqPerIP:        route.LimitReqPerIP,
			Performance:          json.RawMessage(route.PerformanceJSON),
			CacheEnabled:         route.CacheEnabled,
			CachePolicy:          route.CachePolicy,
			CacheRules:           cacheRules,
			CacheShareScope:      cacheShareScope,
			CachePublicPaths:     cachePublicPaths,
			CacheExcludePaths:    cacheExcludePaths,
			CachePurgeGeneration: route.CachePurgeGeneration,
			CachePurgeHistory:    purgeHistory,
			CacheAdvanced:        cacheAdvanced,
			CustomHeaders:        customHeaders,
			BasicAuthEnabled:     route.BasicAuthEnabled,
			BasicAuthUsername:    route.BasicAuthUsername,
			BasicAuthPassword:    route.BasicAuthPassword,
			SiteAuthTTLHours:     route.SiteAuthTTLHours,
			SiteAuthKey:          route.SiteAuthKey,
			SiteOIDCURL:          siteOIDCURL,
			UpstreamType:         upstreamType,
			TunnelID:             tunnelID,
			TunnelTargetAddr:     tunnelTargetAddr,
			TunnelTargetProto:    tunnelTargetProtocol,
			PagesProjectID:       pagesProjectID,
			ComputeProjectID:     computeProjectID,
			ComputeRegionID:      route.ComputeRegionID,
			PagesDeployment:      pagesDeployment,
		})
	}
	return items, nil
}

func attachSnapshotPoWPolicies(ctx context.Context, routes []snapshotRoute) error {
	ids := make([]uint, len(routes))
	for i, route := range routes {
		ids[i] = route.ID
	}
	policies, err := pow.CompileSitePolicies(ctx, ids)
	if err != nil {
		return err
	}
	for i := range routes {
		if policy, found := policies[routes[i].ID]; found {
			routes[i].PoWEnabled, routes[i].PoWConfig = policy.Enabled, &policy.Config
		}
	}
	return nil
}

func buildSnapshotWAFDocument(ctx context.Context, routes []snapshotRoute) (waf.CompiledSiteSnapshot, error) {
	bindings := make([]edgeconfig.WAFBinding, len(routes))
	for i, route := range routes {
		bindings[i] = edgeconfig.WAFBinding{RouteID: route.ID, SiteName: route.SiteName}
	}
	return waf.CompileSiteSnapshot(ctx, bindings)
}

func buildEdgeSettingsSnapshot(ctx context.Context) (edgeSettingsSnapshot, error) {
	values, err := settings.PrimaryValues(ctx, []string{
		model.ConfigKeyEdgeDefaultLimitConnPerServer,
		model.ConfigKeyEdgeDefaultLimitConnPerIP,
		model.ConfigKeyEdgeDefaultLimitRate,
		model.ConfigKeyEdgeDefaultLimitReqPerIP,
		model.ConfigKeyEdgeTrustedProxyCIDRs,
		model.ConfigKeyOriginErrorPageEnabled,
		model.ConfigKeyOriginErrorPageStatusCodes,
		model.ConfigKeyOriginErrorPageHTML,
		model.ConfigKeyOriginErrorPageGetOnly,
		model.ConfigKeyWAFBlockPageEnabled,
		model.ConfigKeyWAFBlockPageHTML,
		model.ConfigKeyPoWPage,
		model.ConfigKeySiteAuthHTML,
		model.ConfigKeySWOfflineEnabled,
		model.ConfigKeySWOfflineHTML,
		model.ConfigKeySWOfflineDomains,
	})
	if err != nil {
		return edgeSettingsSnapshot{}, err
	}
	getNonNegIntConfig := func(key string, defaultVal int) int {
		val, err := strconv.Atoi(values[key])
		if err != nil || val < 0 {
			return defaultVal
		}
		return val
	}

	getBoolConfig := func(key string, defaultVal bool) bool {
		val, err := strconv.ParseBool(values[key])
		if err != nil {
			return defaultVal
		}
		return val
	}

	getStringConfig := func(key string, defaultVal string) string {
		if value, ok := values[key]; ok {
			return value
		}
		return defaultVal
	}

	snapshot := edgeSettingsSnapshot{CacheStaticExtensions: edgeconfig.DefaultStaticCacheExtensions}
	snapshot.TrustedProxyCIDRs = edgeconfig.DefaultTrustedProxyCIDRs()
	if value, ok := values[model.ConfigKeyEdgeTrustedProxyCIDRs]; ok {
		snapshot.TrustedProxyCIDRs = parseTrustedProxyCIDRs(value)
	}
	snapshot.DefaultLimitConnPerServer = getNonNegIntConfig(model.ConfigKeyEdgeDefaultLimitConnPerServer, 0)
	snapshot.DefaultLimitConnPerIP = getNonNegIntConfig(model.ConfigKeyEdgeDefaultLimitConnPerIP, 0)
	snapshot.DefaultLimitRate = strings.ToLower(strings.TrimSpace(getStringConfig(model.ConfigKeyEdgeDefaultLimitRate, "")))
	snapshot.DefaultLimitReqPerIP = strings.ToLower(strings.TrimSpace(getStringConfig(model.ConfigKeyEdgeDefaultLimitReqPerIP, "")))
	snapshot.OriginErrorPageEnabled = getBoolConfig(model.ConfigKeyOriginErrorPageEnabled, true)
	snapshot.OriginErrorPageStatusCodes = parseOriginErrorPageStatusCodes(getStringConfig(model.ConfigKeyOriginErrorPageStatusCodes, `["500-599"]`))
	snapshot.OriginErrorPageHTML = getStringConfig(model.ConfigKeyOriginErrorPageHTML, "")
	snapshot.PoWPage = parsePoWPageConfig(ctx, getStringConfig(model.ConfigKeyPoWPage, "{}"))
	snapshot.SiteAuthHTML = getStringConfig(model.ConfigKeySiteAuthHTML, "")
	snapshot.OriginErrorPageGetOnly = getBoolConfig(model.ConfigKeyOriginErrorPageGetOnly, false)
	snapshot.WAFBlockPageEnabled = getBoolConfig(model.ConfigKeyWAFBlockPageEnabled, true)
	snapshot.WAFBlockPageHTML = getStringConfig(model.ConfigKeyWAFBlockPageHTML, "")
	snapshot.SWOfflineEnabled = getBoolConfig(model.ConfigKeySWOfflineEnabled, false)
	snapshot.SWOfflineHTML = getStringConfig(model.ConfigKeySWOfflineHTML, "")
	var offlineDomains []string
	if json.Unmarshal([]byte(values[model.ConfigKeySWOfflineDomains]), &offlineDomains) == nil {
		snapshot.SWOfflineDomains = offlineDomains
	}
	if snapshot.DefaultLimitRate == "0" {
		snapshot.DefaultLimitRate = ""
	}
	if snapshot.DefaultLimitReqPerIP == "0" {
		snapshot.DefaultLimitReqPerIP = ""
	}
	return snapshot, nil
}

func parseTrustedProxyCIDRs(value string) []string {
	var cidrs []string
	if err := json.Unmarshal([]byte(value), &cidrs); err != nil || cidrs == nil {
		return []string{}
	}
	return cidrs
}

func parsePoWPageConfig(ctx context.Context, raw string) edgeconfig.PoWPageConfig {
	var cfg edgeconfig.PoWPageConfig
	err := json.Unmarshal([]byte(raw), &cfg)
	if err == nil {
		err = edgeconfig.ValidatePoWPageConfig(cfg)
	}
	if err != nil {
		logger.ErrorF(ctx, "[OpenFlareConfig] decode PoW page configuration failed: error=%v", err)
		return edgeconfig.PoWPageConfig{}
	}
	return cfg
}

func parseOriginErrorPageStatusCodes(raw string) []string {
	const defaultTag = "500-599"
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{defaultTag}
	}
	var tags []string
	if err := json.Unmarshal([]byte(trimmed), &tags); err != nil || len(tags) == 0 {
		return []string{defaultTag}
	}
	return tags
}

func buildCertificateSupportFiles(ctx context.Context, routes []snapshotRoute) ([]SupportFile, error) {
	certIDSet := make(map[uint]struct{})
	for _, route := range routes {
		for _, certID := range route.DomainCertIDs {
			if certID != 0 {
				certIDSet[certID] = struct{}{}
			}
		}
	}
	if len(certIDSet) == 0 {
		return []SupportFile{}, nil
	}
	certIDs := make([]uint, 0, len(certIDSet))
	for certID := range certIDSet {
		certIDs = append(certIDs, certID)
	}
	slices.Sort(certIDs)
	files, leaves, err := oftls.SnapshotCertificateFiles(ctx, certIDs)
	if err != nil {
		return nil, err
	}
	for _, route := range routes {
		for index, id := range route.DomainCertIDs {
			if id == 0 || index >= len(route.Domains) {
				continue
			}
			if err := leaves[id].VerifyHostname(route.Domains[index]); err != nil {
				return nil, fmt.Errorf("certificate %d does not cover %s: %w", id, route.Domains[index], err)
			}
		}
	}
	return files, nil
}
