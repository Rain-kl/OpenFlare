// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/pow"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/proxy_route"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/waf"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/zone"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/routeidentity"
)

const upstreamTypeDirect = "direct"

// ZoneSummary identifies a registered root domain.
type ZoneSummary struct {
	ZoneID     string `json:"zone_id"`
	RootDomain string `json:"root_domain"`
}

// ZoneOverview describes one Zone and its registered domains.
type ZoneOverview struct {
	Zone    ZoneSummary     `json:"zone"`
	Domains []DomainSummary `json:"domains"`
}

// ZoneList contains matching registered root domains and optional single-zone overview.
type ZoneList struct {
	Results []ZoneSummary `json:"results"`
	Detail  *ZoneOverview `json:"detail,omitempty"`
}

// DomainSummary identifies a hostname and its bindings.
type DomainSummary struct {
	DomainRecordID string `json:"domain_record_id"`
	ZoneID         string `json:"zone_id"`
	Hostname       string `json:"hostname"`
	SiteID         string `json:"site_id,omitempty"`
	CertificateID  string `json:"certificate_id,omitempty"`
}

// DomainList contains the hostname records in a Zone.
type DomainList struct {
	Results []DomainSummary `json:"results"`
}

// SiteSummary describes a site without authentication secrets.
type SiteSummary struct {
	SiteID       string          `json:"site_id"`
	SiteName     string          `json:"site_name"`
	Domains      []DomainSummary `json:"domains"`
	UpstreamType string          `json:"upstream_type"`
	Upstreams    []string        `json:"upstreams,omitempty"`
	OriginHost   string          `json:"origin_host,omitempty"`
	HTTPSEnabled bool            `json:"https_enabled"`
	Enabled      bool            `json:"enabled"`
}

// SiteList contains matching sites.
type SiteList struct {
	Results []SiteSummary `json:"results"`
}

// SiteWriteResult confirms a site change saved on the controller.
type SiteWriteResult struct {
	Site  SiteSummary `json:"site"`
	State string      `json:"state"`
}

// CreateZoneBody registers a root domain.
type CreateZoneBody struct {
	// Registered root domain such as example.com, without scheme, port or path.
	RootDomain string `json:"root_domain" binding:"required" minLength:"1" maxLength:"253"`
}

// CreateDomainBody registers a hostname with an optional certificate.
type CreateDomainBody struct {
	// Exact hostname such as www.example.com, or an explicit wildcard such as *.example.com; omit scheme, port and path.
	Hostname string `json:"hostname" binding:"required" minLength:"1" maxLength:"253"`
	// Certificate record ID from openflare_certificate_list. Required before binding the hostname to an HTTPS site.
	CertificateID string `json:"certificate_id"`
}

// UpdateDomainBody updates hostname and certificate binding on an existing domain record.
type UpdateDomainBody struct {
	// Exact hostname such as www.example.com, or an explicit wildcard such as *.example.com.
	Hostname string `json:"hostname" binding:"required" minLength:"1" maxLength:"253"`
	// Certificate record ID from openflare_certificate_list; omit or pass empty string to clear.
	CertificateID string `json:"certificate_id"`
}

// SiteDetail extends SiteSummary with non-secret upstream binding metadata.
type SiteDetail struct {
	SiteSummary
	OriginID             string `json:"origin_id,omitempty"`
	PagesProjectID       string `json:"pages_project_id,omitempty"`
	ComputeProjectID     string `json:"compute_project_id,omitempty"`
	ComputeRegionID      string `json:"compute_region_id,omitempty"`
	TunnelID             string `json:"tunnel_id,omitempty"`
	TunnelTargetAddr     string `json:"tunnel_target_addr,omitempty"`
	TunnelTargetProtocol string `json:"tunnel_target_protocol,omitempty"`
}

// SiteFullDetail combines site target bindings, reverse proxy settings, and optional security bindings.
type SiteFullDetail struct {
	SiteDetail
	Settings   SiteSettings `json:"settings"`
	PoW        *SitePoW     `json:"pow,omitempty"`
	WAFFlowIDs []string     `json:"waf_flow_ids,omitempty"`
}

// ZoneDeleted confirms removal of an empty Zone.
type ZoneDeleted struct {
	ZoneID string `json:"zone_id"`
	State  string `json:"state"`
}

// DomainDeleted confirms removal of an unbound domain record.
type DomainDeleted struct {
	DomainRecordID string `json:"domain_record_id"`
	State          string `json:"state"`
}

// SiteDeleted confirms removal of a website.
type SiteDeleted struct {
	SiteID string `json:"site_id"`
	State  string `json:"state"`
}

// CreateSiteBody defines configuration for creating a direct, compute, pages, or tunnel website.
type CreateSiteBody struct {
	// Unique display name for the new site.
	SiteName string `json:"site_name" binding:"required" minLength:"1" maxLength:"128"`
	// Unbound domain record IDs from openflare_domain_list. Use decimal strings, not hostnames.
	DomainRecordIDs []string `json:"domain_record_ids" binding:"required"`
	// Upstream backend type (defaults to direct): direct, compute, pages, or tunnel.
	UpstreamType string `json:"upstream_type,omitempty" enums:"direct,compute,pages,tunnel"`
	// Ordered direct HTTP(S) URLs when upstream_type is direct (unless origin_id is used).
	Upstreams []string `json:"upstreams,omitempty"`
	// Optional shared origin record ID when upstream_type is direct.
	OriginID string `json:"origin_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Optional upstream Host header override for direct sites.
	OriginHost string `json:"origin_host,omitempty" maxLength:"253"`
	// Whether the site serves traffic on creation (defaults to true).
	Enabled *bool `json:"enabled,omitempty"`
	// True enables browser-facing HTTPS and requires a covering certificate on each domain. False serves HTTP only.
	EnableHTTPS bool `json:"enable_https" binding:"required"`
	// Redirect HTTP requests to HTTPS (requires enable_https).
	RedirectHTTP bool `json:"redirect_http,omitempty"`
	// Compute project ID when upstream_type is compute.
	ComputeProjectID string `json:"compute_project_id,omitempty"`
	// Optional Compute region tag ID (0 or omitted for main region).
	ComputeRegionID string `json:"compute_region_id,omitempty"`
	// Pages project ID when upstream_type is pages.
	PagesProjectID string `json:"pages_project_id,omitempty"`
	// Tunnel ID when upstream_type is tunnel.
	TunnelID string `json:"tunnel_id,omitempty"`
	// Tunnel target host:port when upstream_type is tunnel.
	TunnelTargetAddr string `json:"tunnel_target_addr,omitempty" maxLength:"255"`
	// Tunnel target protocol (http or https) when upstream_type is tunnel.
	TunnelTargetProtocol string `json:"tunnel_target_protocol,omitempty" enums:"http,https"`
	// Optional JSON object string of tunnel forwarding options.
	TunnelOptionsJSON string `json:"tunnel_options_json,omitempty" maxLength:"4096"`
}

// UpdateSiteBody applies partial atomic updates to a website's domains, upstreams, or reverse proxy settings.
type UpdateSiteBody struct {
	// Display name for the site.
	SiteName *string `json:"site_name,omitempty" minLength:"1" maxLength:"128"`
	// Complete replacement list of domain record IDs bound to this site (mutually exclusive with add_domain_record_ids).
	DomainRecordIDs *[]string `json:"domain_record_ids,omitempty"`
	// Additional unbound domain record IDs to append to this site (mutually exclusive with domain_record_ids).
	AddDomainRecordIDs []string `json:"add_domain_record_ids,omitempty"`
	// Upstream backend type: direct, compute, pages, or tunnel.
	UpstreamType *string `json:"upstream_type,omitempty" enums:"direct,compute,pages,tunnel"`
	// Replacement direct HTTP(S) upstream URLs. Detaches any previous origin_id unless origin_id is also supplied.
	Upstreams *[]string `json:"upstreams,omitempty"`
	// Optional shared origin record ID when upstream_type is direct.
	OriginID *string `json:"origin_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Optional upstream Host header override for direct sites (empty string clears).
	OriginHost *string `json:"origin_host,omitempty" maxLength:"253"`
	// Compute project ID when upstream_type is compute.
	ComputeProjectID *string `json:"compute_project_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Optional Compute region tag ID.
	ComputeRegionID *string `json:"compute_region_id,omitempty" pattern:"^(0|[1-9][0-9]{0,18})$"`
	// Pages project ID when upstream_type is pages.
	PagesProjectID *string `json:"pages_project_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Tunnel ID when upstream_type is tunnel.
	TunnelID *string `json:"tunnel_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Tunnel target host:port when upstream_type is tunnel.
	TunnelTargetAddr *string `json:"tunnel_target_addr,omitempty" maxLength:"255"`
	// Tunnel target protocol (http or https) when upstream_type is tunnel.
	TunnelTargetProtocol *string `json:"tunnel_target_protocol,omitempty" enums:"http,https"`
	// Optional JSON object string of tunnel forwarding options.
	TunnelOptionsJSON *string `json:"tunnel_options_json,omitempty" maxLength:"4096"`
	// Whether the site serves traffic.
	Enabled *bool `json:"enabled,omitempty"`
	// Whether the site serves HTTPS (each bound domain needs a covering certificate).
	EnableHTTPS *bool `json:"enable_https,omitempty"`
	// Whether HTTP/2 is enabled on the HTTPS listener.
	EnableHTTP2 *bool `json:"enable_http2,omitempty"`
	// Whether to redirect HTTP to HTTPS (requires HTTPS).
	RedirectHTTP *bool `json:"redirect_http,omitempty"`
	// Whether edge caching is enabled.
	CacheEnabled *bool `json:"cache_enabled,omitempty"`
	// Cache policy: static, all, suffix, path_prefix, or path_exact.
	CachePolicy *string `json:"cache_policy,omitempty" enums:"static,all,suffix,path_prefix,path_exact"`
	// Replacement custom cache rules (empty array clears rules when permitted).
	CacheRules *[]string `json:"cache_rules,omitempty"`
	// Cache sharing scope: origin_explicit, public_paths, or edge_protected.
	CacheShareScope *string `json:"cache_share_scope,omitempty" enums:"origin_explicit,public_paths,edge_protected"`
	// Replacement public resource path prefixes used by the public_paths share scope.
	CachePublicPaths *[]string `json:"cache_public_paths,omitempty"`
	// Replacement excluded cache path prefixes that always bypass reads and writes.
	CacheExcludePaths *[]string `json:"cache_exclude_paths,omitempty"`
	// Replacement custom response headers (empty array clears them).
	CustomHeaders *[]proxy_route.CustomHeaderInput `json:"custom_headers,omitempty"`
	// Partial site connection, bandwidth, and request limits.
	Limits *proxy_route.SiteLimitsPatch `json:"limits,omitempty"`
}

func registerSiteBindings(handlers map[string]operationFunc) {
	handlers["openflare_zone_list"] = listZones
	handlers["openflare_zone_create"] = createZone
	handlers["openflare_zone_delete"] = deleteZone
	handlers["openflare_domain_list"] = listDomains
	handlers["openflare_domain_create"] = createDomain
	handlers["openflare_domain_update"] = updateDomain
	handlers["openflare_domain_delete"] = deleteDomain
	handlers["openflare_site_list"] = listSites
	handlers["openflare_site_overview"] = siteOverview
	handlers["openflare_site_get"] = getSite
	handlers["openflare_site_create"] = createSite
	handlers["openflare_site_update"] = updateSite
	handlers["openflare_site_delete"] = deleteSite
	handlers["openflare_site_set_auth"] = setSiteAuth
	handlers["openflare_site_set_pow"] = setSitePoW
}

const savedState = "saved_on_controller"

func decimalID(id uint) string { return strconv.FormatUint(uint64(id), 10) }

func summarizeDomainRecord(id, zoneID uint, hostname string, proxyRouteID, certID *uint) DomainSummary {
	result := DomainSummary{DomainRecordID: decimalID(id), ZoneID: decimalID(zoneID), Hostname: hostname}
	if proxyRouteID != nil {
		result.SiteID = decimalID(*proxyRouteID)
	}
	if certID != nil {
		result.CertificateID = decimalID(*certID)
	}
	return result
}

func summarizeDomain(item cpsite.ZoneDomain) DomainSummary {
	return summarizeDomainRecord(item.ID, item.ZoneID, item.Domain, item.ProxyRouteID, item.CertID)
}

func summarizeSite(view *proxy_route.View) SiteSummary {
	result := SiteSummary{
		SiteID: decimalID(view.ID), SiteName: view.SiteName, Domains: make([]DomainSummary, 0, len(view.ZoneDomains)),
		UpstreamType: view.UpstreamType, HTTPSEnabled: view.EnableHTTPS, Enabled: view.Enabled,
	}
	for _, item := range view.ZoneDomains {
		result.Domains = append(result.Domains, summarizeDomainRecord(item.ID, item.ZoneID, item.Domain, &view.ID, item.CertID))
	}
	if view.UpstreamType == upstreamTypeDirect || view.UpstreamType == "" {
		result.UpstreamType = upstreamTypeDirect
		result.OriginHost = view.OriginHost
		result.Upstreams = safeUpstreamURLs(view.UpstreamList)
	}
	return result
}

// @ID openflare_zone_list
// @Summary List registered root domains or inspect one Zone
// @Description Resolve a registered root domain to its zone_id, or supply zone_id to include its domain records overview.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param root_domain query string false "Exact registered root domain filter" maxlength(253)
// @Param zone_id query string false "Optional Zone record ID to include overview and registered hostnames"
// @Success 200 {object} OperationResponse{data=ZoneList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"zone list","scope":"sites:read","effect":"read","parameters":{"zone_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/zones [get]
func listZones(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	if zonePtr, err := optionalRecordID(input, "zone_id"); err != nil {
		return nil, invalidArguments(err)
	} else if zonePtr != nil {
		overview, err := zone.GetOverview(ctx, *zonePtr)
		if err != nil {
			return nil, resourceFailure(ctx, "get zone overview", err)
		}
		domains := make([]DomainSummary, 0, len(overview.Domains))
		for _, item := range overview.Domains {
			domains = append(domains, summarizeDomain(item))
		}
		summary := ZoneSummary{ZoneID: decimalID(overview.Zone.ID), RootDomain: overview.Zone.Domain}
		detail := ZoneOverview{Zone: summary, Domains: domains}
		return ZoneList{Results: []ZoneSummary{summary}, Detail: &detail}, nil
	}
	items, err := zone.List(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "list zones", err)
	}
	result := ZoneList{Results: make([]ZoneSummary, 0)}
	for _, item := range items {
		if input["root_domain"] == "" || strings.EqualFold(item.Domain, input["root_domain"]) {
			result.Results = append(result.Results, ZoneSummary{ZoneID: decimalID(item.ID), RootDomain: item.Domain})
		}
	}
	return result, nil
}

// @ID openflare_zone_create
// @Summary Register a root domain in OpenFlare
// @Description Create a Zone under which hostnames can be registered. This does not buy a domain or change DNS. Use openflare_zone_list to check for an existing Zone.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body CreateZoneBody true "Registered root domain"
// @Success 200 {object} OperationResponse{data=ZoneSummary}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"zone create","scope":"sites:write","effect":"write"}
// @Router /api/v1/automation/zones [post]
func createZone(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	if _, err := routeidentity.NormalizeDomain(input["root_domain"]); err != nil {
		return nil, invalidArguments(errors.New("root_domain must be a registered root domain without a scheme, port or path"))
	}
	item, err := zone.Create(ctx, zone.Input{Domain: input["root_domain"]})
	if err != nil {
		return nil, zoneFailure(ctx, "create zone", err)
	}
	return ZoneSummary{ZoneID: decimalID(item.ID), RootDomain: item.Domain}, nil
}

// @ID openflare_zone_delete
// @Summary Delete an empty Zone
// @Description Delete a Zone record. Fails with conflict if any domain records still exist under the Zone.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param zone_id path string true "Zone record ID from openflare_zone_list"
// @Success 200 {object} OperationResponse{data=ZoneDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"zone delete","scope":"sites:write","effect":"write","parameters":{"zone_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/zones/{zone_id} [delete]
func deleteZone(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "zone_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := zone.Delete(ctx, id); err != nil {
		return nil, zoneFailure(ctx, "delete zone", err)
	}
	return ZoneDeleted{ZoneID: decimalID(id), State: savedState}, nil
}

// @ID openflare_domain_list
// @Summary List hostnames in a Zone
// @Description Return hostname records under the selected Zone, including their certificate and site bindings. Use domain_record_id to bind an unbound hostname or create a site.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param zone_id path string true "Zone record ID from openflare_zone_list"
// @Success 200 {object} OperationResponse{data=DomainList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"domain list","scope":"sites:read","effect":"read","parameters":{"zone_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/zones/{zone_id}/domains [get]
func listDomains(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	zoneID, err := recordID(input, "zone_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := zone.GetOverview(ctx, zoneID)
	if err != nil {
		return nil, resourceFailure(ctx, "list domains", err)
	}
	result := DomainList{Results: make([]DomainSummary, 0, len(item.Domains))}
	for _, domain := range item.Domains {
		result.Results = append(result.Results, summarizeDomain(domain))
	}
	return result, nil
}

// @ID openflare_domain_create
// @Summary Register a hostname under an existing Zone
// @Description Register a hostname in OpenFlare. This does not publish DNS or bind the hostname to a site. For HTTPS, first select an existing covering certificate.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param zone_id path string true "Zone record ID from openflare_zone_list"
// @Param body body CreateDomainBody true "Hostname and optional certificate"
// @Success 200 {object} OperationResponse{data=DomainSummary}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"domain create","scope":"sites:write","effect":"write","parameters":{"zone_id":{"pattern":"^[1-9][0-9]{0,18}$"},"certificate_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/zones/{zone_id}/domains [post]
func createDomain(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	zoneID, err := recordID(input, "zone_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	params := zone.DomainInput{Domain: input["hostname"]}
	if _, err := routeidentity.NormalizeDomain(params.Domain); err != nil {
		return nil, invalidArguments(errors.New("hostname must be an exact or wildcard DNS hostname without a scheme, port or path"))
	}
	if _, supplied := input[paramCertificateID]; supplied {
		id, err := recordID(input, paramCertificateID)
		if err != nil {
			return nil, invalidArguments(err)
		}
		params.CertID = &id
	}
	item, err := zone.CreateDomain(ctx, zoneID, params)
	if err != nil {
		return nil, zoneFailure(ctx, "create domain", err)
	}
	return summarizeDomain(*item), nil
}

// @ID openflare_domain_update
// @Summary Update hostname or certificate on a domain record
// @Description Update the hostname or associated TLS certificate ID for a domain under a Zone.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param zone_id path string true "Zone record ID from openflare_zone_list"
// @Param domain_record_id path string true "Domain record ID from openflare_domain_list"
// @Param body body UpdateDomainBody true "Updated hostname and certificate binding"
// @Success 200 {object} OperationResponse{data=DomainSummary}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"domain update","scope":"sites:write","effect":"write","parameters":{"zone_id":{"pattern":"^[1-9][0-9]{0,18}$"},"domain_record_id":{"pattern":"^[1-9][0-9]{0,18}$"},"certificate_id":{"pattern":"^([1-9][0-9]{0,18})?$"}}}
// @Router /api/v1/automation/zones/{zone_id}/domains/{domain_record_id} [patch]
func updateDomain(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	zoneID, err := recordID(input, "zone_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	domainID, err := recordID(input, "domain_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if _, err := routeidentity.NormalizeDomain(input["hostname"]); err != nil {
		return nil, invalidArguments(errors.New("hostname must be an exact or wildcard DNS hostname without a scheme, port or path"))
	}
	params := zone.DomainInput{Domain: input["hostname"]}
	certID, err := optionalRecordID(input, paramCertificateID)
	if err != nil {
		return nil, invalidArguments(err)
	}
	params.CertID = certID
	updated, err := zone.UpdateDomain(ctx, zoneID, domainID, params)
	if err != nil {
		return nil, zoneFailure(ctx, "update domain", err)
	}
	return summarizeDomain(*updated), nil
}

// @ID openflare_domain_delete
// @Summary Delete an unbound domain record
// @Description Delete a domain record from a Zone. Fails if the domain is currently bound to any site.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param zone_id path string true "Zone record ID from openflare_zone_list"
// @Param domain_record_id path string true "Domain record ID from openflare_domain_list"
// @Success 200 {object} OperationResponse{data=DomainDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"domain delete","scope":"sites:write","effect":"write","parameters":{"zone_id":{"pattern":"^[1-9][0-9]{0,18}$"},"domain_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/zones/{zone_id}/domains/{domain_record_id} [delete]
func deleteDomain(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	zoneID, err := recordID(input, "zone_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	domainID, err := recordID(input, "domain_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := zone.DeleteDomain(ctx, zoneID, domainID); err != nil {
		return nil, zoneFailure(ctx, "delete domain", err)
	}
	return DomainDeleted{DomainRecordID: decimalID(domainID), State: savedState}, nil
}

// @ID openflare_site_list
// @Summary List websites and their upstreams
// @Description Resolve an existing site's name or hostname to its site_id and read its domain bindings and upstreams. Omit search to list all sites. Does not test upstream connectivity.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param search query string false "Literal case-insensitive substring of site name or registered hostname" maxlength(253)
// @Success 200 {object} OperationResponse{data=SiteList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"site list","scope":"sites:read","effect":"read"}
// @Router /api/v1/automation/sites [get]
func listSites(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	items, err := proxy_route.ListProxyRoutes(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "list sites", err)
	}
	result := SiteList{Results: make([]SiteSummary, 0)}
	search := strings.ToLower(input["search"])
	for _, item := range items {
		match := strings.Contains(strings.ToLower(item.SiteName), search)
		for _, domain := range item.ZoneDomains {
			match = match || strings.Contains(strings.ToLower(domain.Domain), search)
		}
		if match {
			result.Results = append(result.Results, summarizeSite(item))
		}
	}
	return result, nil
}

// @ID openflare_site_get
// @Summary Get full website details and reverse proxy settings
// @Description Read one site's domain bindings, upstream target IDs, reverse proxy settings, rate limits, authentication mode, and independent PoW and WAF bindings (when permitted by security:read). Credentials and header values are omitted.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param site_id path string true "Site record ID from openflare_site_list"
// @Success 200 {object} OperationResponse{data=SiteFullDetail}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"site get","scope":"sites:read","effect":"read","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/sites/{site_id} [get]
func getSite(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "site_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := proxy_route.GetProxyRoute(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get site", err)
	}
	out := SiteFullDetail{SiteDetail: detailSite(view), Settings: summarizeSiteSettings(view)}
	if actor.permits("security:read") {
		if policy, err := pow.GetPolicy(ctx, id); err == nil {
			out.PoW = &SitePoW{SiteID: decimalID(id), Enabled: policy.Enabled, Config: policy.Config}
		}
		if flowIDs, err := waf.ListSiteRuleGroupIDs(ctx, id); err == nil {
			out.WAFFlowIDs = boundFlowIDStrings(flowIDs)
		}
	}
	return out, nil
}

// @ID openflare_site_create
// @Summary Create a direct, compute, pages, or tunnel website
// @Description Create a website with bound domain records using direct upstreams (or origin_id), or an Edge Compute, Pages, or Tunnel backend. DNS is unchanged.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body CreateSiteBody true "New website settings"
// @Success 200 {object} OperationResponse{data=SiteWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"site create","scope":"sites:write","effect":"write"}
// @Router /api/v1/automation/sites [post]
func createSite(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body CreateSiteBody
	if err := decodeBodyFields("openflare_site_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	domains, err := parseRecordIDList(body.DomainRecordIDs, "domain_record_ids must contain positive decimal record ID strings")
	if err != nil {
		return nil, invalidArguments(err)
	}
	upstreamType := body.UpstreamType
	if upstreamType == "" {
		upstreamType = upstreamTypeDirect
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	req := proxy_route.Input{
		SiteName: body.SiteName, ZoneDomainIDs: domains, UpstreamType: upstreamType,
		Upstreams: body.Upstreams, OriginHost: body.OriginHost,
		Enabled: enabled, EnableHTTPS: body.EnableHTTPS, RedirectHTTP: body.RedirectHTTP,
		TunnelTargetAddr: body.TunnelTargetAddr, TunnelTargetProtocol: body.TunnelTargetProtocol, TunnelOptionsJSON: body.TunnelOptionsJSON,
	}
	if failure := applyAppTargetIDs(&req, body.ComputeProjectID, body.ComputeRegionID, body.PagesProjectID, body.TunnelID, body.OriginID); failure != nil {
		return nil, failure
	}
	var view *proxy_route.View
	if upstreamType == upstreamTypeDirect && body.OriginID == "" {
		if len(body.Upstreams) == 0 {
			return nil, invalidArguments(errors.New("upstreams or origin_id is required for direct websites"))
		}
		view, err = proxy_route.CreateDirectSite(ctx, req)
	} else {
		view, err = proxy_route.CreateProxyRoute(ctx, req)
	}
	if err != nil {
		return nil, siteFailure(ctx, "create site", err)
	}
	return SiteWriteResult{Site: summarizeSite(view), State: savedState}, nil
}

// @ID openflare_site_update
// @Summary Partially update a website's routing, upstreams, or settings
// @Description Atomically apply any subset of website updates: rename, add or replace domain bindings, switch upstreams/origin/app targets, or update HTTPS, HTTP/2, redirect, cache, custom headers, and rate limits.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param site_id path string true "Site record ID from openflare_site_list"
// @Param body body UpdateSiteBody true "Partial website routing or proxy settings update"
// @Success 200 {object} OperationResponse{data=SiteWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"site update","scope":"sites:write","effect":"write","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"},"cache_rules":{"minItems":0,"maxItems":256},"cache_public_paths":{"minItems":0,"maxItems":128},"cache_exclude_paths":{"minItems":0,"maxItems":128},"custom_headers":{"minItems":0,"maxItems":64}}}
// @Router /api/v1/automation/sites/{site_id} [patch]
func updateSite(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "site_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body UpdateSiteBody
	if err := decodeBodyFields("openflare_site_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	if body.DomainRecordIDs != nil && len(body.AddDomainRecordIDs) > 0 {
		return nil, invalidArguments(errors.New("domain_record_ids and add_domain_record_ids cannot be combined"))
	}
	patch := extractSiteSettingsPatch(body)
	if !hasSiteRoutingUpdate(body) && body.Upstreams == nil && body.OriginHost == nil && len(body.AddDomainRecordIDs) == 0 && !hasSiteSettingsPatch(patch) {
		return nil, invalidArguments(errors.New("at least one site update field must be provided"))
	}
	addDomainIDs, err := parseRecordIDList(body.AddDomainRecordIDs, "add_domain_record_ids must contain positive decimal record ID strings")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var replaceDomainIDs []uint
	if body.DomainRecordIDs != nil {
		replaceDomainIDs, err = parseRecordIDList(*body.DomainRecordIDs, "domain_record_ids must contain positive decimal record ID strings")
		if err != nil {
			return nil, invalidArguments(err)
		}
	}
	if failure := applySiteUpdateTx(ctx, id, body, patch, replaceDomainIDs, addDomainIDs); failure != nil {
		return nil, failure
	}
	view, err := proxy_route.GetProxyRoute(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "load site", err)
	}
	return SiteWriteResult{Site: summarizeSite(view), State: savedState}, nil
}

func extractSiteSettingsPatch(body UpdateSiteBody) proxy_route.SettingsPatch {
	return proxy_route.SettingsPatch{
		Enabled: body.Enabled, EnableHTTPS: body.EnableHTTPS, EnableHTTP2: body.EnableHTTP2,
		RedirectHTTP: body.RedirectHTTP, CacheEnabled: body.CacheEnabled, CachePolicy: body.CachePolicy,
		CacheRules: body.CacheRules, CacheShareScope: body.CacheShareScope,
		CachePublicPaths: body.CachePublicPaths, CacheExcludePaths: body.CacheExcludePaths,
		CustomHeaders: body.CustomHeaders, Limits: body.Limits,
	}
}

func hasSiteSettingsPatch(patch proxy_route.SettingsPatch) bool {
	return patch.Enabled != nil || patch.EnableHTTPS != nil || patch.EnableHTTP2 != nil ||
		patch.RedirectHTTP != nil || patch.CacheEnabled != nil || patch.CachePolicy != nil ||
		patch.CacheRules != nil || patch.CacheShareScope != nil || patch.CachePublicPaths != nil ||
		patch.CacheExcludePaths != nil || patch.CustomHeaders != nil || patch.Limits != nil
}

func hasSiteRoutingUpdate(body UpdateSiteBody) bool {
	return body.SiteName != nil || body.DomainRecordIDs != nil || body.UpstreamType != nil ||
		body.OriginID != nil || body.ComputeProjectID != nil || body.ComputeRegionID != nil ||
		body.PagesProjectID != nil || body.TunnelID != nil || body.TunnelTargetAddr != nil ||
		body.TunnelTargetProtocol != nil || body.TunnelOptionsJSON != nil
}

func applySiteUpdateTx(
	ctx context.Context,
	id uint,
	body UpdateSiteBody,
	patch proxy_route.SettingsPatch,
	replaceDomains []uint,
	addDomains []uint,
) *operationError {
	var opErr *operationError
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		if failure := applySiteRoutingOrUpstreams(txCtx, id, body, replaceDomains); failure != nil {
			opErr = failure
			return errors.New("abort site update tx")
		}
		if hasSiteSettingsPatch(patch) && body.EnableHTTPS != nil && !*body.EnableHTTPS {
			if err := proxy_route.PatchSettings(txCtx, id, patch); err != nil {
				opErr = mapSitePatchError(txCtx, err)
				return errors.New("abort site update tx")
			}
		}
		for _, domainID := range addDomains {
			if _, err := proxy_route.BindDomain(txCtx, id, domainID); err != nil {
				opErr = siteFailure(txCtx, "bind domain", err)
				return errors.New("abort site update tx")
			}
		}
		if hasSiteSettingsPatch(patch) && (body.EnableHTTPS == nil || *body.EnableHTTPS) {
			if err := proxy_route.PatchSettings(txCtx, id, patch); err != nil {
				opErr = mapSitePatchError(txCtx, err)
				return errors.New("abort site update tx")
			}
		}
		return nil
	})
	if opErr != nil {
		return opErr
	}
	if err != nil {
		return siteFailure(ctx, "update site", err)
	}
	return nil
}

func applySiteRoutingOrUpstreams(ctx context.Context, id uint, body UpdateSiteBody, replaceDomains []uint) *operationError {
	if !hasSiteRoutingUpdate(body) {
		return updateDirectSiteUpstreamsOnly(ctx, id, body)
	}
	current, err := proxy_route.GetProxyRoute(ctx, id)
	if err != nil {
		return resourceFailure(ctx, "load site", err)
	}
	req := buildSiteUpdateInput(current, body, replaceDomains)
	if failure := applyUpdateTargetFields(&req, body); failure != nil {
		return failure
	}
	if _, err := proxy_route.UpdateProxyRoute(ctx, id, req); err != nil {
		return siteFailure(ctx, "update site", err)
	}
	return nil
}

func updateDirectSiteUpstreamsOnly(ctx context.Context, id uint, body UpdateSiteBody) *operationError {
	if body.Upstreams != nil {
		if _, err := proxy_route.SetDirectUpstreams(ctx, id, *body.Upstreams, body.OriginHost); err != nil {
			return siteFailure(ctx, "set upstreams", err)
		}
		return nil
	}
	if body.OriginHost == nil {
		return nil
	}
	current, err := proxy_route.GetProxyRoute(ctx, id)
	if err != nil {
		return resourceFailure(ctx, "load site", err)
	}
	if _, err := proxy_route.SetDirectUpstreams(ctx, id, current.UpstreamList, body.OriginHost); err != nil {
		return siteFailure(ctx, "set upstreams", err)
	}
	return nil
}

func buildSiteUpdateInput(current *proxy_route.View, body UpdateSiteBody, replaceDomains []uint) proxy_route.Input {
	req := proxy_route.Input{
		SiteName: current.SiteName, ZoneDomainIDs: current.ZoneDomainIDs, UpstreamType: current.UpstreamType,
		Upstreams: current.UpstreamList, OriginHost: current.OriginHost, OriginID: current.OriginID,
		Enabled: current.Enabled, EnableHTTPS: current.EnableHTTPS, EnableHTTP2: &current.EnableHTTP2,
		RedirectHTTP: current.RedirectHTTP, LimitConnPerServer: current.LimitConnPerServer,
		LimitConnPerIP: current.LimitConnPerIP, LimitRate: current.LimitRate, LimitReqPerIP: current.LimitReqPerIP,
		CacheEnabled: current.CacheEnabled, CachePolicy: current.CachePolicy, CacheRules: current.CacheRuleList,
		CacheShareScope: current.CacheShareScope, CachePublicPaths: current.CachePublicPathList, CacheExcludePaths: current.CacheExcludePathList,
		CustomHeaders: current.CustomHeaderList, BasicAuthEnabled: current.BasicAuthEnabled,
		BasicAuthUsername: current.BasicAuthUsername, BasicAuthPassword: current.BasicAuthPassword,
		ComputeProjectID: current.ComputeProjectID, ComputeRegionID: current.ComputeRegionID,
		PagesProjectID: current.PagesProjectID, TunnelID: current.TunnelID,
		TunnelTargetAddr: current.TunnelTargetAddr, TunnelTargetProtocol: current.TunnelTargetProtocol,
		TunnelOptionsJSON: current.TunnelOptionsJSON,
	}
	if current.SiteAuthTTLHours > 0 {
		ttl := current.SiteAuthTTLHours
		req.SiteAuthTTLHours = &ttl
	}
	if body.SiteName != nil {
		req.SiteName = *body.SiteName
	}
	if body.DomainRecordIDs != nil {
		req.ZoneDomainIDs = replaceDomains
	}
	if body.UpstreamType != nil {
		req.UpstreamType = *body.UpstreamType
	}
	if body.Upstreams != nil {
		req.Upstreams = *body.Upstreams
		if body.OriginID == nil {
			req.OriginID = nil
		}
	}
	if body.OriginHost != nil {
		req.OriginHost = *body.OriginHost
	}
	return req
}

func applyUpdateTargetFields(req *proxy_route.Input, body UpdateSiteBody) *operationError {
	var computeID, computeRegionID, pagesID, tunnelID, originID string
	if body.ComputeProjectID != nil {
		computeID = *body.ComputeProjectID
	}
	if body.ComputeRegionID != nil {
		computeRegionID = *body.ComputeRegionID
	}
	if body.PagesProjectID != nil {
		pagesID = *body.PagesProjectID
	}
	if body.TunnelID != nil {
		tunnelID = *body.TunnelID
	}
	if body.OriginID != nil {
		originID = *body.OriginID
	}
	if body.TunnelTargetAddr != nil {
		req.TunnelTargetAddr = *body.TunnelTargetAddr
	}
	if body.TunnelTargetProtocol != nil {
		req.TunnelTargetProtocol = *body.TunnelTargetProtocol
	}
	if body.TunnelOptionsJSON != nil {
		req.TunnelOptionsJSON = *body.TunnelOptionsJSON
	}
	return applyAppTargetIDs(req, computeID, computeRegionID, pagesID, tunnelID, originID)
}

func mapSitePatchError(ctx context.Context, err error) *operationError {
	if errors.Is(err, proxy_route.ErrInvalidSiteSettings) {
		return invalidArguments(err)
	}
	return siteFailure(ctx, "patch site settings", err)
}

// @ID openflare_site_delete
// @Summary Delete a website and unbind its domains
// @Description Delete the selected proxy route and release its bound domain records.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param site_id path string true "Site record ID from openflare_site_list"
// @Success 200 {object} OperationResponse{data=SiteDeleted}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"site delete","scope":"sites:write","effect":"write","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/sites/{site_id} [delete]
func deleteSite(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "site_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := proxy_route.DeleteProxyRoute(ctx, id); err != nil {
		return nil, siteFailure(ctx, "delete site", err)
	}
	return SiteDeleted{SiteID: decimalID(id), State: savedState}, nil
}

func siteFailure(ctx context.Context, operation string, err error) *operationError {
	if errors.Is(err, proxy_route.ErrInvalidDirectSite) {
		return invalidArguments(err)
	}
	if errors.Is(err, proxy_route.ErrNotDirectSite) || errors.Is(err, proxy_route.ErrSiteConflict) {
		return &operationError{http.StatusConflict, "SITE_CONFLICT", err.Error()}
	}
	return resourceFailure(ctx, operation, err)
}

func zoneFailure(ctx context.Context, operation string, err error) *operationError {
	switch {
	case errors.Is(err, zone.ErrDomainExists):
		return &operationError{http.StatusConflict, "DOMAIN_EXISTS", err.Error()}
	case errors.Is(err, zone.ErrInvalidZoneRoot), errors.Is(err, zone.ErrDomainOutsideZone):
		return invalidArguments(err)
	case errors.Is(err, zone.ErrCertificateNotFound):
		return &operationError{http.StatusNotFound, "CERTIFICATE_NOT_FOUND", err.Error()}
	default:
		return resourceFailure(ctx, operation, err)
	}
}

func safeUpstreamURLs(upstreams []string) []string {
	result := make([]string, 0, len(upstreams))
	for _, upstream := range upstreams {
		parsed, err := url.Parse(upstream)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != schemeHTTP && parsed.Scheme != "https") {
			continue
		}
		parsed.User, parsed.RawQuery, parsed.Fragment, parsed.RawFragment, parsed.ForceQuery = nil, "", "", "", false
		result = append(result, parsed.String())
	}
	return result
}

func detailSite(view *proxy_route.View) SiteDetail {
	detail := SiteDetail{
		SiteSummary:          summarizeSite(view),
		TunnelTargetAddr:     view.TunnelTargetAddr,
		TunnelTargetProtocol: view.TunnelTargetProtocol,
	}
	if view.OriginID != nil {
		detail.OriginID = decimalID(*view.OriginID)
	}
	if view.PagesProjectID != nil {
		detail.PagesProjectID = decimalID(*view.PagesProjectID)
	}
	if view.ComputeProjectID != nil {
		detail.ComputeProjectID = decimalID(*view.ComputeProjectID)
	}
	if view.ComputeRegionID > 0 {
		detail.ComputeRegionID = decimalID(view.ComputeRegionID)
	}
	if view.TunnelID != nil {
		detail.TunnelID = decimalID(*view.TunnelID)
	}
	return detail
}

func applyAppTargetIDs(req *proxy_route.Input, computeID, computeRegionID, pagesID, tunnelID, originID string) *operationError {
	if computeID != "" {
		id, err := parseBodyID(computeID, "compute_project_id")
		if err != nil {
			return invalidArguments(err)
		}
		req.ComputeProjectID = &id
	}
	if computeRegionID != "" {
		id, err := parseUintID(computeRegionID, "compute_region_id must be a non-negative decimal ID", true)
		if err != nil {
			return invalidArguments(err)
		}
		req.ComputeRegionID = id
	}
	if pagesID != "" {
		id, err := parseBodyID(pagesID, "pages_project_id")
		if err != nil {
			return invalidArguments(err)
		}
		req.PagesProjectID = &id
	}
	if tunnelID != "" {
		id, err := parseBodyID(tunnelID, "tunnel_id")
		if err != nil {
			return invalidArguments(err)
		}
		req.TunnelID = &id
	}
	if originID != "" {
		id, err := parseBodyID(originID, "origin_id")
		if err != nil {
			return invalidArguments(err)
		}
		req.OriginID = &id
	}
	return nil
}
