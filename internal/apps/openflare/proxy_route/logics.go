// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/orchestrator"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"gorm.io/gorm"
)

// CustomHeaderInput 自定义响应头。
type CustomHeaderInput struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Input 代理规则创建/更新请求。
type Input struct {
	SiteName             string              `json:"site_name"`
	ZoneDomainIDs        []uint              `json:"zone_domain_ids"`
	OriginID             *uint               `json:"origin_id"`
	OriginURL            string              `json:"origin_url"`
	OriginScheme         string              `json:"origin_scheme"`
	OriginAddress        string              `json:"origin_address"`
	OriginPort           string              `json:"origin_port"`
	OriginURI            string              `json:"origin_uri"`
	OriginHost           string              `json:"origin_host"`
	Upstreams            []string            `json:"upstreams"`
	Enabled              bool                `json:"enabled"`
	EnableHTTPS          bool                `json:"enable_https"`
	EnableHTTP2          *bool               `json:"enable_http2"`
	RedirectHTTP         bool                `json:"redirect_http"`
	LimitConnPerServer   int                 `json:"limit_conn_per_server"`
	LimitConnPerIP       int                 `json:"limit_conn_per_ip"`
	LimitRate            string              `json:"limit_rate"`
	LimitReqPerIP        string              `json:"limit_req_per_ip"`
	CacheEnabled         bool                `json:"cache_enabled"`
	CachePolicy          string              `json:"cache_policy"`
	CacheRules           []string            `json:"cache_rules"`
	CacheShareScope      string              `json:"cache_share_scope"`
	CachePublicPaths     []string            `json:"cache_public_paths"`
	CacheExcludePaths    []string            `json:"cache_exclude_paths"`
	CacheAdvanced        *CacheAdvancedInput `json:"cache_advanced,omitempty"`
	CustomHeaders        []CustomHeaderInput `json:"custom_headers"`
	BasicAuthEnabled     bool                `json:"basic_auth_enabled"`
	BasicAuthUsername    string              `json:"basic_auth_username"`
	BasicAuthPassword    string              `json:"basic_auth_password"`
	SiteAuthTTLHours     *int                `json:"site_auth_ttl_hours"`
	SiteOIDC             *SiteOIDCConfig     `json:"site_oidc,omitempty"`
	UpstreamType         string              `json:"upstream_type"`
	TunnelID             *uint               `json:"tunnel_id"`
	TunnelTargetAddr     string              `json:"tunnel_target_addr"`
	TunnelTargetProtocol string              `json:"tunnel_target_protocol"`
	TunnelOptionsJSON    string              `json:"tunnel_options_json"`
	PagesProjectID       *uint               `json:"pages_project_id"`
	ComputeRegionID      uint                `json:"compute_region_id"`
	ComputeProjectID     *uint               `json:"compute_project_id"`
	preserveAuth         bool
}

// UnmarshalJSON marks non-authentication route edits so omitted auth fields never erase stored policies.
func (in *Input) UnmarshalJSON(data []byte) error {
	type inputAlias Input
	var decoded inputAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	hasAuth := false
	for k := range keys {
		switch strings.ToLower(k) {
		case "basic_auth_enabled", "basic_auth_username", "basic_auth_password", "site_auth_ttl_hours", "site_oidc":
			hasAuth = true
		}
		if hasAuth {
			break
		}
	}
	decoded.preserveAuth = !hasAuth
	*in = Input(decoded)
	return nil
}

var nonAuthProxyRouteFields = []string{
	"SiteName", "OriginID", "OriginURL", "OriginHost", "Upstreams",
	"Enabled", "EnableHTTPS", "EnableHTTP2", "RedirectHTTP",
	"LimitConnPerServer", "LimitConnPerIP", "LimitRate", "LimitReqPerIP",
	"CacheEnabled", "CachePolicy", "CacheRules", "CacheShareScope", "CachePublicPaths", "CacheExcludePaths", "CustomHeaders",
	"UpstreamType", "TunnelID", "TunnelTargetAddr", "TunnelTargetProtocol",
	"TunnelOptionsJSON", "PagesProjectID", "ComputeProjectID", "ComputeRegionID",
}

// View 代理规则视图。
type View struct {
	ID                   uint                `json:"id"`
	SiteName             string              `json:"site_name"`
	ZoneDomainIDs        []uint              `json:"zone_domain_ids"`
	ZoneDomains          []ZoneDomainView    `json:"zone_domains"`
	OriginID             *uint               `json:"origin_id"`
	OriginURL            string              `json:"origin_url"`
	OriginHost           string              `json:"origin_host"`
	Upstreams            string              `json:"upstreams"`
	UpstreamList         []string            `json:"upstream_list"`
	Enabled              bool                `json:"enabled"`
	EnableHTTPS          bool                `json:"enable_https"`
	EnableHTTP2          bool                `json:"enable_http2"`
	RedirectHTTP         bool                `json:"redirect_http"`
	LimitConnPerServer   int                 `json:"limit_conn_per_server"`
	LimitConnPerIP       int                 `json:"limit_conn_per_ip"`
	LimitRate            string              `json:"limit_rate"`
	LimitReqPerIP        string              `json:"limit_req_per_ip"`
	CacheEnabled         bool                `json:"cache_enabled"`
	CachePolicy          string              `json:"cache_policy"`
	CacheRules           string              `json:"cache_rules"`
	CacheRuleList        []string            `json:"cache_rule_list"`
	CacheShareScope      string              `json:"cache_share_scope"`
	CachePublicPaths     string              `json:"cache_public_paths"`
	CachePublicPathList  []string            `json:"cache_public_path_list"`
	CacheExcludePaths    string              `json:"cache_exclude_paths"`
	CacheExcludePathList []string            `json:"cache_exclude_path_list"`
	CachePurgeGeneration uint64              `json:"cache_purge_generation"`
	CacheAdvanced        *CacheAdvancedView  `json:"cache_advanced"`
	CustomHeaders        string              `json:"custom_headers"`
	CustomHeaderList     []CustomHeaderInput `json:"custom_header_list"`
	BasicAuthEnabled     bool                `json:"basic_auth_enabled"`
	BasicAuthUsername    string              `json:"basic_auth_username"`
	BasicAuthPassword    string              `json:"basic_auth_password"`
	SiteAuthTTLHours     int                 `json:"site_auth_ttl_hours"`
	SiteOIDC             *SiteOIDCConfig     `json:"site_oidc,omitempty"`
	UpstreamType         string              `json:"upstream_type"`
	TunnelID             *uint               `json:"tunnel_id"`
	TunnelTargetAddr     string              `json:"tunnel_target_addr"`
	TunnelTargetProtocol string              `json:"tunnel_target_protocol"`
	TunnelOptionsJSON    string              `json:"tunnel_options_json"`
	PagesProjectID       *uint               `json:"pages_project_id"`
	ComputeRegionID      uint                `json:"compute_region_id"`
	ComputeProjectID     *uint               `json:"compute_project_id"`
	CreatedAt            time.Time           `json:"created_at"`
	UpdatedAt            time.Time           `json:"updated_at"`
}

// ZoneDomainView is the route-safe representation of a bound Zone domain.
type ZoneDomainView struct {
	ID     uint   `json:"id"`
	ZoneID uint   `json:"zone_id"`
	Domain string `json:"domain"`
	CertID *uint  `json:"cert_id"`
}

// ListProxyRoutes 列出全部代理规则。
func ListProxyRoutes(ctx context.Context) ([]*View, error) {
	routes, err := cpsite.ListProxyRoutesWithDomains(ctx)
	if err != nil {
		return nil, err
	}
	return buildProxyRouteViews(routes)
}

// GetProxyRoute 获取代理规则详情。
func GetProxyRoute(ctx context.Context, id uint) (*View, error) {
	route, err := cpsite.GetProxyRouteByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return buildProxyRouteView(ctx, route)
}

// CreateProxyRoute 创建代理规则。
func CreateProxyRoute(ctx context.Context, input Input) (*View, error) {
	route, err := buildProxyRoute(ctx, nil, input)
	if err != nil {
		return nil, err
	}
	if err = db.WithinTx(ctx, func(txCtx context.Context) error {
		if err := lockComputeRegionForRoute(txCtx, route); err != nil {
			return err
		}
		if err := lockPagesProjectsForRouteMutation(txCtx, 0, route); err != nil {
			return err
		}
		if err := validateLockedServerAddressForOIDC(txCtx, route); err != nil {
			return err
		}
		if err := cpsite.CreateProxyRouteRecord(txCtx, route); err != nil {
			return err
		}
		return cpsite.ReplaceZoneDomainRouteBindings(txCtx, route.ID, input.ZoneDomainIDs)
	}); err != nil {
		if mapped := mapProxyRoutePersistError(err); mapped != nil {
			return nil, mapped
		}
		return nil, err
	}
	tunnel.SiteBindingsChanged(ctx, 0, tunnelIDForRoute(route))
	return buildProxyRouteView(ctx, route)
}

// UpdateProxyRoute 更新代理规则。
func UpdateProxyRoute(ctx context.Context, id uint, input Input) (*View, error) {
	var previousTunnelID uint
	var route *cpsite.ProxyRoute
	if err := db.WithinTx(ctx, func(txCtx context.Context) error {
		locked, err := cpsite.LockRoute(txCtx, id)
		if err != nil {
			return err
		}
		previousTunnelID = tunnelIDForRoute(locked)
		previousPagesProjectID := pagesProjectIDForRoute(locked)
		previousAuthKey := locked.SiteAuthKey
		updatedRoute, err := buildProxyRoute(txCtx, locked, input)
		if err != nil {
			return err
		}
		if err := lockComputeRegionForRoute(txCtx, updatedRoute); err != nil {
			return err
		}
		if err := lockPagesProjectsForRouteMutation(txCtx, previousPagesProjectID, updatedRoute); err != nil {
			return err
		}
		if err := validateLockedServerAddressForOIDC(txCtx, updatedRoute); err != nil {
			return err
		}
		if input.preserveAuth {
			if err := cpsite.UpdateProxyRouteFields(txCtx, updatedRoute, nonAuthProxyRouteFields); err != nil {
				return err
			}
		} else {
			updated, err := cpsite.UpdateProxyRouteRecord(txCtx, updatedRoute, previousAuthKey)
			if err != nil {
				return err
			}
			if !updated {
				return conflictError(errProxyRouteAuthChanged)
			}
		}
		route = updatedRoute
		return cpsite.ReplaceZoneDomainRouteBindings(txCtx, updatedRoute.ID, input.ZoneDomainIDs)
	}); err != nil {
		if mapped := mapProxyRoutePersistError(err); mapped != nil {
			return nil, mapped
		}
		return nil, err
	}
	tunnel.SiteBindingsChanged(ctx, previousTunnelID, tunnelIDForRoute(route))
	return buildProxyRouteView(ctx, route)
}

// UpdateSiteRouting locks the route and applies non-authentication routing updates
// without reading or writing authentication columns.
func UpdateSiteRouting(ctx context.Context, id uint, mutate func(current *View) (Input, error)) (*View, error) {
	var previousTunnelID uint
	var route *cpsite.ProxyRoute
	if err := db.WithinTx(ctx, func(txCtx context.Context) error {
		locked, err := cpsite.LockRoute(txCtx, id)
		if err != nil {
			return err
		}
		previousTunnelID = tunnelIDForRoute(locked)
		previousPagesProjectID := pagesProjectIDForRoute(locked)
		currentView, err := buildProxyRouteView(txCtx, locked)
		if err != nil {
			return err
		}
		input, err := mutate(currentView)
		if err != nil {
			return err
		}
		input.preserveAuth = true
		updatedRoute, err := buildProxyRoute(txCtx, locked, input)
		if err != nil {
			return err
		}
		if err := lockComputeRegionForRoute(txCtx, updatedRoute); err != nil {
			return err
		}
		if err := lockPagesProjectsForRouteMutation(txCtx, previousPagesProjectID, updatedRoute); err != nil {
			return err
		}
		if err := cpsite.UpdateProxyRouteFields(txCtx, updatedRoute, nonAuthProxyRouteFields); err != nil {
			return err
		}
		route = updatedRoute
		return cpsite.ReplaceZoneDomainRouteBindings(txCtx, updatedRoute.ID, input.ZoneDomainIDs)
	}); err != nil {
		if mapped := mapProxyRoutePersistError(err); mapped != nil {
			return nil, mapped
		}
		return nil, err
	}
	tunnel.SiteBindingsChanged(ctx, previousTunnelID, tunnelIDForRoute(route))
	return buildProxyRouteView(ctx, route)
}

func validateLockedServerAddressForOIDC(txCtx context.Context, route *cpsite.ProxyRoute) error {
	if route.SiteOIDCSourceID == 0 {
		return nil
	}
	cfg, err := settings.LockSystemConfigByKey(txCtx, model.ConfigKeyServerAddress)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return badRequestError(errProxyRouteOIDCOrigin)
	}
	if err != nil {
		return err
	}
	if _, err := edgeconfig.SiteOIDCOrigin(cfg.Value); err != nil {
		return badRequestError(errProxyRouteOIDCOrigin)
	}
	return nil
}

func mapProxyRoutePersistError(err error) error {
	if err == nil {
		return nil
	}
	if db.IsUniqueConstraintError(err) {
		return conflictError(errProxyRouteIdentityExists)
	}
	if errors.Is(err, cpsite.ErrZoneDomainBoundToAnotherRoute) {
		return conflictError(errProxyRouteZoneDomainBound)
	}
	if errors.Is(err, cpsite.ErrZoneDomainNotFound) {
		return notFoundError(errProxyRouteZoneDomainNotFound, err)
	}
	return nil
}

func pagesProjectIDForRoute(route *cpsite.ProxyRoute) uint {
	if route == nil || route.UpstreamType != edgeconfig.UpstreamTypePages || route.PagesProjectID == nil {
		return 0
	}
	return *route.PagesProjectID
}

func lockPagesProjectsForRouteMutation(ctx context.Context, previousProjectID uint, route *cpsite.ProxyRoute) error {
	nextProjectID := pagesProjectIDForRoute(route)
	var projectIDs []uint
	if previousProjectID != 0 {
		projectIDs = append(projectIDs, previousProjectID)
	}
	if nextProjectID != 0 && nextProjectID != previousProjectID {
		projectIDs = append(projectIDs, nextProjectID)
	}
	slices.Sort(projectIDs)

	for _, projectID := range projectIDs {
		err := pages.LockRouteBinding(ctx, projectID, projectID == nextProjectID)
		if errors.Is(err, gorm.ErrRecordNotFound) && projectID != nextProjectID {
			continue
		}
		if err != nil {
			return mapPagesRouteBindingError(err)
		}
	}
	return nil
}

// DeleteProxyRoute 删除代理规则。
func DeleteProxyRoute(ctx context.Context, id uint) error {
	route, err := cpsite.GetProxyRouteByID(ctx, id)
	if err != nil {
		return err
	}
	previousTunnelID := tunnelIDForRoute(route)
	if err := orchestrator.DeleteProxyRouteAndUnbind(ctx, id); err != nil {
		return err
	}
	tunnel.SiteBindingsChanged(ctx, previousTunnelID, 0)
	return nil
}

func tunnelIDForRoute(route *cpsite.ProxyRoute) uint {
	if route == nil || route.UpstreamType != edgeconfig.UpstreamTypeTunnel || route.TunnelID == nil {
		return 0
	}
	return *route.TunnelID
}

func buildProxyRoute(ctx context.Context, route *cpsite.ProxyRoute, input Input) (*cpsite.ProxyRoute, error) {
	domains, err := loadProxyRouteZoneDomains(ctx, input.ZoneDomainIDs)
	if err != nil {
		return nil, err
	}
	siteName := strings.TrimSpace(input.SiteName)

	upstreamType := edgeconfig.NormalizeUpstreamType(input.UpstreamType)
	_, originID, upstreams, err := resolveProxyRouteUpstreams(ctx, upstreamType, input)
	if err != nil {
		return nil, err
	}
	originHost := strings.TrimSpace(input.OriginHost)
	cachePolicy, cacheShareScope, cacheRules, cachePublicPaths, cacheExcludePaths, err := resolveProxyRouteCacheInput(input)
	if err != nil {
		return nil, err
	}
	customHeaders, err := normalizeCustomHeaders(input.CustomHeaders)
	if err != nil {
		return nil, err
	}
	limitConnPerServer, err := normalizeProxyRouteLimitConnValue(input.LimitConnPerServer, "limit_conn_per_server")
	if err != nil {
		return nil, err
	}
	limitConnPerIP, err := normalizeProxyRouteLimitConnValue(input.LimitConnPerIP, "limit_conn_per_ip")
	if err != nil {
		return nil, err
	}
	limitRate, err := normalizeProxyRouteLimitRate(input.LimitRate)
	if err != nil {
		return nil, err
	}
	limitReqPerIP, err := normalizeProxyRouteLimitReqPerIP(input.LimitReqPerIP)
	if err != nil {
		return nil, err
	}
	if err := validateProxyRouteZoneDomainCertificates(ctx, domains, input.EnableHTTPS); err != nil {
		return nil, err
	}
	jsonFields, err := marshalProxyRouteJSONFields(upstreams, cacheRules, cachePublicPaths, cacheExcludePaths, customHeaders)
	if err != nil {
		return nil, err
	}

	if err := validateProxyRouteSiteName(siteName); err != nil {
		return nil, err
	}
	if err := validateProxyRouteSiteNameUniqueness(ctx, route, siteName); err != nil {
		return nil, err
	}
	if err := validateOriginHost(originHost); err != nil {
		return nil, err
	}
	if input.RedirectHTTP && !input.EnableHTTPS {
		return nil, badRequestError(errProxyRouteRedirectHTTP)
	}

	if route == nil {
		route = &cpsite.ProxyRoute{CacheAdvancedJSON: "{}"}
	}
	if input.preserveAuth && route.ID != 0 {
		if !input.EnableHTTPS && (route.SiteAuthTTLHours > 0 || route.SiteOIDCSourceID != 0) {
			return nil, badRequestError(errProxyRouteSiteAuthHTTPS)
		}
		input.BasicAuthEnabled = route.BasicAuthEnabled
		input.BasicAuthUsername = route.BasicAuthUsername
		input.BasicAuthPassword = route.BasicAuthPassword
	} else if err := applyProxyRouteAuth(ctx, route, &input); err != nil {
		return nil, err
	}
	cacheAdvancedJSON, err := resolveCacheAdvancedJSON(input.CacheAdvanced, route.CacheAdvancedJSON)
	if err != nil {
		return nil, err
	}
	route.CacheAdvancedJSON = cacheAdvancedJSON
	applyProxyRouteHTTP2(route, input)
	populateProxyRouteFields(route, input, resolvedRouteFields{
		siteName:           siteName,
		originID:           originID,
		upstreams:          upstreams,
		originHost:         originHost,
		cachePolicy:        cachePolicy,
		cacheShareScope:    cacheShareScope,
		limitConnPerServer: limitConnPerServer,
		limitConnPerIP:     limitConnPerIP,
		limitRate:          limitRate,
		limitReqPerIP:      limitReqPerIP,
		upstreamType:       upstreamType,
		jsonFields:         jsonFields,
	})
	if err := applyProxyRouteUpstreamType(ctx, route, upstreamType, input); err != nil {
		return nil, err
	}
	return route, nil
}

func buildProxyRouteViews(routes []*cpsite.ProxyRoute) ([]*View, error) {
	views := make([]*View, 0, len(routes))
	for _, route := range routes {
		view, err := proxyRouteViewWithDomains(route, route.ZoneDomains)
		if err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}

func buildProxyRouteView(ctx context.Context, route *cpsite.ProxyRoute) (*View, error) {
	if route == nil {
		return nil, errors.New("proxy route is nil")
	}
	domains, err := cpsite.ListZoneDomainsByRouteID(ctx, route.ID)
	if err != nil {
		return nil, err
	}
	return proxyRouteViewWithDomains(route, domains)
}

func proxyRouteViewWithDomains(route *cpsite.ProxyRoute, domains []cpsite.ZoneDomain) (*View, error) {
	upstreams := []string{}
	if route.UpstreamType != edgeconfig.UpstreamTypeCompute {
		var err error
		upstreams, err = decodeStoredUpstreams(route.Upstreams, route.OriginURL)
		if err != nil {
			return nil, err
		}
	}
	cacheRules, err := decodeStoredCacheRules(route.CacheRules)
	if err != nil {
		return nil, err
	}
	cachePublicPaths, err := decodeStoredCachePublicPaths(route.CachePublicPaths)
	if err != nil {
		return nil, err
	}
	cacheExcludePaths, err := decodeStoredCacheExcludePaths(route.CacheExcludePaths)
	if err != nil {
		return nil, err
	}
	advanced, err := edgeconfig.DecodeStoredRouteCacheAdvanced(route.CacheAdvancedJSON)
	if err != nil {
		return nil, err
	}
	customHeaders, err := decodeStoredCustomHeaders(route.CustomHeaders)
	if err != nil {
		return nil, err
	}
	oidc, err := decodeStoredSiteOIDC(route)
	if err != nil {
		return nil, err
	}
	zoneDomainIDs := make([]uint, 0, len(domains))
	zoneDomains := make([]ZoneDomainView, 0, len(domains))
	for _, domain := range domains {
		zoneDomainIDs = append(zoneDomainIDs, domain.ID)
		zoneDomains = append(zoneDomains, ZoneDomainView{ID: domain.ID, ZoneID: domain.ZoneID, Domain: domain.Domain, CertID: domain.CertID})
	}
	return &View{
		ID:                   route.ID,
		SiteName:             route.SiteName,
		ZoneDomainIDs:        zoneDomainIDs,
		ZoneDomains:          zoneDomains,
		OriginID:             route.OriginID,
		OriginURL:            route.OriginURL,
		OriginHost:           route.OriginHost,
		Upstreams:            route.Upstreams,
		UpstreamList:         upstreams,
		Enabled:              route.Enabled,
		EnableHTTPS:          route.EnableHTTPS,
		EnableHTTP2:          route.EnableHTTP2,
		RedirectHTTP:         route.RedirectHTTP,
		LimitConnPerServer:   route.LimitConnPerServer,
		LimitConnPerIP:       route.LimitConnPerIP,
		LimitRate:            route.LimitRate,
		LimitReqPerIP:        route.LimitReqPerIP,
		CacheEnabled:         route.CacheEnabled,
		CachePolicy:          displayCachePolicy(route.CacheEnabled, route.CachePolicy),
		CacheRules:           route.CacheRules,
		CacheRuleList:        cacheRules,
		CacheShareScope:      displayCacheShareScope(route.CacheEnabled, route.CacheShareScope),
		CachePublicPaths:     route.CachePublicPaths,
		CachePublicPathList:  cachePublicPaths,
		CacheExcludePaths:    route.CacheExcludePaths,
		CacheExcludePathList: cacheExcludePaths,
		CachePurgeGeneration: route.CachePurgeGeneration,
		CacheAdvanced:        buildCacheAdvancedView(advanced),
		CustomHeaders:        route.CustomHeaders,
		CustomHeaderList:     customHeaders,
		BasicAuthEnabled:     route.BasicAuthEnabled,
		BasicAuthUsername:    route.BasicAuthUsername,
		BasicAuthPassword:    route.BasicAuthPassword,
		SiteAuthTTLHours:     route.SiteAuthTTLHours,
		SiteOIDC:             oidc,
		UpstreamType:         route.UpstreamType,
		TunnelID:             route.TunnelID,
		TunnelTargetAddr:     route.TunnelTargetAddr,
		TunnelTargetProtocol: route.TunnelTargetProtocol,
		TunnelOptionsJSON:    route.TunnelOptionsJSON,
		PagesProjectID:       route.PagesProjectID,
		ComputeProjectID:     route.ComputeProjectID,
		ComputeRegionID:      route.ComputeRegionID,
		CreatedAt:            route.CreatedAt,
		UpdatedAt:            route.UpdatedAt,
	}, nil
}
