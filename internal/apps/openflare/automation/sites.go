// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/proxy_route"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/zone"
	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	"github.com/Rain-kl/OpenFlare/internal/openflare/routeidentity"
)

// ZoneSummary identifies a registered root domain.
type ZoneSummary struct {
	ZoneID     string `json:"zone_id"`
	RootDomain string `json:"root_domain"`
}

// ZoneList contains matching registered root domains.
type ZoneList struct {
	Results []ZoneSummary `json:"results"`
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

// CertificateSummary exposes certificate metadata without PEM data or keys.
type CertificateSummary struct {
	CertificateID string    `json:"certificate_id"`
	Name          string    `json:"name"`
	PrimaryDomain string    `json:"primary_domain"`
	OtherDomains  string    `json:"other_domains"`
	NotAfter      time.Time `json:"not_after"`
	Status        string    `json:"status"`
}

// CertificateList contains selectable certificate references.
type CertificateList struct {
	Results []CertificateSummary `json:"results"`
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

// DomainBindingResult confirms domain association saved on the controller.
type DomainBindingResult struct {
	Domain DomainSummary `json:"domain"`
	State  string        `json:"state"`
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

// CreateSiteBody defines the initial configuration for a direct site.
type CreateSiteBody struct {
	// Unique display name for the new site.
	SiteName string `json:"site_name" binding:"required" minLength:"1" maxLength:"128"`
	// Unbound domain record IDs from openflare_domain_list. Use decimal strings, not hostnames.
	DomainRecordIDs []string `json:"domain_record_ids" binding:"required"`
	// Ordered direct HTTP(S) URLs including scheme and optional port. No credentials, query strings or fragments. Multiple upstreams must share a scheme and have no path prefix.
	Upstreams []string `json:"upstreams" binding:"required"`
	// Optional upstream Host override. If omitted, use normal edge Host handling.
	OriginHost string `json:"origin_host" maxLength:"253"`
	// True enables browser-facing HTTPS and requires a covering certificate on each domain. False serves HTTP only. Independent of upstream URL schemes.
	EnableHTTPS bool `json:"enable_https" binding:"required"`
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

// ZoneOverview describes one Zone and its registered domains.
type ZoneOverview struct {
	Zone    ZoneSummary     `json:"zone"`
	Domains []DomainSummary `json:"domains"`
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

// CleanupDomainsResult reports how many unlinked domains were deleted from a Zone.
type CleanupDomainsResult struct {
	ZoneID       string `json:"zone_id"`
	DeletedCount int64  `json:"deleted_count"`
	State        string `json:"state"`
}

// SiteDeleted confirms removal of a website.
type SiteDeleted struct {
	SiteID string `json:"site_id"`
	State  string `json:"state"`
}

// UpdateDomainBody updates hostname and certificate binding on an existing domain record.
type UpdateDomainBody struct {
	// Exact hostname such as www.example.com, or an explicit wildcard such as *.example.com.
	Hostname string `json:"hostname" binding:"required" minLength:"1" maxLength:"253"`
	// Certificate record ID from openflare_certificate_list; omit or pass empty string to clear.
	CertificateID string `json:"certificate_id"`
}

// CreateAppSiteBody creates a compute, pages, or tunnel backed website.
type CreateAppSiteBody struct {
	// Unique display name for the new site.
	SiteName string `json:"site_name" binding:"required" minLength:"1" maxLength:"128"`
	// Unbound domain record IDs from openflare_domain_list.
	DomainRecordIDs []string `json:"domain_record_ids" binding:"required"`
	// Upstream backend type: compute, pages, or tunnel.
	UpstreamType string `json:"upstream_type" binding:"required" enums:"compute,pages,tunnel"`
	// Whether the site serves traffic on creation (defaults to true).
	Enabled *bool `json:"enabled,omitempty"`
	// Enable browser-facing HTTPS (requires covering certificates on each bound domain).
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

// UpdateSiteBody replaces core routing, domain bindings, and upstream target for an existing site.
type UpdateSiteBody struct {
	// Display name for the site.
	SiteName string `json:"site_name" binding:"required" minLength:"1" maxLength:"128"`
	// Complete replacement list of domain record IDs bound to this site (must be non-empty).
	DomainRecordIDs []string `json:"domain_record_ids" binding:"required"`
	// Upstream backend type: direct, compute, pages, or tunnel.
	UpstreamType string `json:"upstream_type" binding:"required" enums:"direct,compute,pages,tunnel"`
	// Whether the site is enabled.
	Enabled bool `json:"enabled" binding:"required"`
	// Whether browser-facing HTTPS is enabled.
	EnableHTTPS bool `json:"enable_https" binding:"required"`
	// Redirect HTTP to HTTPS (requires enable_https).
	RedirectHTTP bool `json:"redirect_http,omitempty"`
	// Direct HTTP(S) upstream URLs when upstream_type is direct (unless origin_id is used).
	Upstreams []string `json:"upstreams,omitempty"`
	// Optional shared origin ID when upstream_type is direct.
	OriginID string `json:"origin_id,omitempty"`
	// Optional upstream Host header override for direct sites.
	OriginHost string `json:"origin_host,omitempty" maxLength:"253"`
	// Compute project ID when upstream_type is compute.
	ComputeProjectID string `json:"compute_project_id,omitempty"`
	// Optional Compute region tag ID.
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

func registerSiteBindings(handlers map[string]operationFunc) {
	handlers["openflare_zone_list"] = listZones
	handlers["openflare_zone_create"] = createZone
	handlers["openflare_zone_update"] = updateZone
	handlers["openflare_zone_delete"] = deleteZone
	handlers["openflare_zone_overview"] = getZoneOverview
	handlers["openflare_zone_stats"] = getZoneStats
	handlers["openflare_domain_list"] = listDomains
	handlers["openflare_domain_create"] = createDomain
	handlers["openflare_domain_update"] = updateDomain
	handlers["openflare_domain_delete"] = deleteDomain
	handlers["openflare_domain_cleanup_unlinked"] = cleanupUnlinkedDomains
	handlers["openflare_certificate_list"] = listCertificates
	handlers["openflare_site_list"] = listSites
	handlers["openflare_site_overview"] = siteOverview
	handlers["openflare_site_get"] = getSite
	handlers["openflare_site_create"] = createSite
	handlers["openflare_site_create_app"] = createAppSite
	handlers["openflare_site_update"] = updateSite
	handlers["openflare_site_delete"] = deleteSite
	handlers["openflare_site_bind_domain"] = bindDomain
	handlers["openflare_site_set_upstreams"] = setUpstreams
	handlers["openflare_site_get_settings"] = getSiteSettings
	handlers["openflare_site_patch_settings"] = patchSiteSettings
	handlers["openflare_site_set_auth"] = setSiteAuth
	handlers["openflare_site_get_pow"] = getSitePoW
	handlers["openflare_site_set_pow"] = setSitePoW
}

// SetUpstreamsBody replaces one site's direct upstreams.
type SetUpstreamsBody struct {
	// Complete replacement list of direct HTTP(S) origin URLs without credentials, query strings or fragments. Multiple upstreams must share a scheme and have no path prefix.
	Upstreams []string `json:"upstreams" binding:"required"`
	// New upstream Host override. Omit to preserve the existing override or pass an empty string to clear it.
	OriginHost *string `json:"origin_host" maxLength:"253"`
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
	result := SiteSummary{SiteID: decimalID(view.ID), SiteName: view.SiteName, Domains: make([]DomainSummary, 0, len(view.ZoneDomains)), UpstreamType: view.UpstreamType, HTTPSEnabled: view.EnableHTTPS, Enabled: view.Enabled}
	for _, item := range view.ZoneDomains {
		result.Domains = append(result.Domains, summarizeDomainRecord(item.ID, item.ZoneID, item.Domain, &view.ID, item.CertID))
	}
	if view.UpstreamType == "direct" || view.UpstreamType == "" {
		result.UpstreamType = "direct"
		result.OriginHost = view.OriginHost
		result.Upstreams = safeUpstreamURLs(view.UpstreamList)
	}
	return result
}


// @ID openflare_zone_list
// @Summary List registered root domains
// @Description Resolve a registered root domain to its zone_id before adding hostnames. Omit root_domain to list all zones.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param root_domain query string false "Exact registered root domain; omit to list all zones" maxlength(253)
// @Success 200 {object} OperationResponse{data=ZoneList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"zone list","scope":"sites:read","effect":"read"}
// @Router /api/v1/automation/zones [get]
func listZones(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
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
	if _, supplied := input["certificate_id"]; supplied {
		id, err := recordID(input, "certificate_id")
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

// @ID openflare_certificate_list
// @Summary List existing TLS certificates
// @Description Return certificate IDs, configured hostnames, expiration and issuance status. Select a ready certificate covering the target hostname. No private keys or certificate files are returned.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=CertificateList}
// @Failure 401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"certificate list","scope":"sites:read","effect":"read"}
// @Router /api/v1/automation/certificates [get]
func listCertificates(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	items, err := cpcert.ListCertificates(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "list certificates", err)
	}
	result := CertificateList{Results: make([]CertificateSummary, 0, len(items))}
	for _, item := range items {
		result.Results = append(result.Results, CertificateSummary{CertificateID: decimalID(item.ID), Name: item.Name, PrimaryDomain: item.PrimaryDomain, OtherDomains: item.OtherDomains, NotAfter: item.NotAfter, Status: item.ApplyStatus})
	}
	return result, nil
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

// @ID openflare_site_create
// @Summary Create an enabled direct reverse-proxy website
// @Description Create one enabled site with the specified unbound domain records and direct upstreams. Resolve domain_record_ids with openflare_domain_list. The result confirms controller storage only; check node status after synchronization. DNS is unchanged.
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
	var ids, upstreams []string
	if err := json.Unmarshal([]byte(input["domain_record_ids"]), &ids); err != nil {
		return nil, invalidArguments(err)
	}
	if err := json.Unmarshal([]byte(input["upstreams"]), &upstreams); err != nil {
		return nil, invalidArguments(err)
	}
	domains, err := parseRecordIDList(ids, "domain_record_ids must contain positive decimal record ID strings")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := proxy_route.CreateDirectSite(ctx, proxy_route.Input{
		SiteName: input["site_name"], ZoneDomainIDs: domains, OriginHost: input["origin_host"], Upstreams: upstreams,
		Enabled: true, EnableHTTPS: input["enable_https"] == boolTrueString,
	})
	if err != nil {
		return nil, siteFailure(ctx, "create site", err)
	}
	return SiteWriteResult{Site: summarizeSite(view), State: savedState}, nil
}

// @ID openflare_site_bind_domain
// @Summary Add a registered hostname to an existing website
// @Description Bind one domain to a site without removing its other domains. An existing binding to another site is rejected. HTTPS sites require a covering certificate on the domain. DNS is unchanged.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param site_id path string true "Site record ID from openflare_site_list"
// @Param domain_record_id path string true "Hostname record ID from openflare_domain_list"
// @Success 200 {object} OperationResponse{data=DomainBindingResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"site bind-domain","scope":"sites:write","effect":"write","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"},"domain_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/sites/{site_id}/domains/{domain_record_id} [post]
func bindDomain(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	siteID, err := recordID(input, "site_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	domainID, err := recordID(input, "domain_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	domain, err := proxy_route.BindDomain(ctx, siteID, domainID)
	if err != nil {
		return nil, siteFailure(ctx, "bind domain", err)
	}
	return DomainBindingResult{Domain: summarizeDomain(*domain), State: savedState}, nil
}

// @ID openflare_site_set_upstreams
// @Summary Replace the upstream URLs of one direct website
// @Description Replace all direct upstream URLs for the selected site. Use openflare_site_list to read current URLs and decide which to retain. This detaches the previous shared origin record without changing other sites. Domain, frontend HTTPS, caching and authentication settings are preserved. Tunnel and Pages sites are rejected.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param site_id path string true "Site record ID from openflare_site_list"
// @Param body body SetUpstreamsBody true "Replacement direct upstreams"
// @Success 200 {object} OperationResponse{data=SiteWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"site set-upstreams","scope":"sites:write","effect":"write","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/sites/{site_id}/upstreams [patch]
func setUpstreams(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	siteID, err := recordID(input, "site_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var upstreams []string
	if err := json.Unmarshal([]byte(input["upstreams"]), &upstreams); err != nil {
		return nil, invalidArguments(err)
	}
	var originHost *string
	if host, exists := input["origin_host"]; exists {
		originHost = &host
	}
	view, err := proxy_route.SetDirectUpstreams(ctx, siteID, upstreams, originHost)
	if err != nil {
		return nil, siteFailure(ctx, "set upstreams", err)
	}
	return SiteWriteResult{Site: summarizeSite(view), State: savedState}, nil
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

// @ID openflare_zone_update
// @Summary Rename a registered root domain Zone
// @Description Update the root domain string of an existing Zone when compatible with existing hostnames.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param zone_id path string true "Zone record ID from openflare_zone_list"
// @Param body body CreateZoneBody true "Updated root domain"
// @Success 200 {object} OperationResponse{data=ZoneSummary}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"zone update","scope":"sites:write","effect":"write","parameters":{"zone_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/zones/{zone_id} [patch]
func updateZone(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "zone_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if _, err := routeidentity.NormalizeDomain(input["root_domain"]); err != nil {
		return nil, invalidArguments(errors.New("root_domain must be a registered root domain without a scheme, port or path"))
	}
	updated, err := zone.Update(ctx, id, zone.Input{Domain: input["root_domain"]})
	if err != nil {
		return nil, zoneFailure(ctx, "update zone", err)
	}
	return ZoneSummary{ZoneID: decimalID(updated.ID), RootDomain: updated.Domain}, nil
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

// @ID openflare_zone_overview
// @Summary Get Zone overview and domain bindings
// @Description Return a Zone summary together with all hostname records under it.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param zone_id path string true "Zone record ID from openflare_zone_list"
// @Success 200 {object} OperationResponse{data=ZoneOverview}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"zone overview","scope":"sites:read","effect":"read","parameters":{"zone_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/zones/{zone_id}/overview [get]
func getZoneOverview(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "zone_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	overview, err := zone.GetOverview(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get zone overview", err)
	}
	domains := make([]DomainSummary, 0, len(overview.Domains))
	for _, item := range overview.Domains {
		domains = append(domains, summarizeDomain(item))
	}
	return ZoneOverview{Zone: ZoneSummary{ZoneID: decimalID(overview.Zone.ID), RootDomain: overview.Zone.Domain}, Domains: domains}, nil
}

// @ID openflare_zone_stats
// @Summary Read traffic analytics for one Zone
// @Description Return request, bandwidth, status distribution, and bucketed traffic trends for one Zone over 24h, 7d, or 30d.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param zone_id path string true "Zone record ID from openflare_zone_list"
// @Param range query string false "Time window: 24h, 7d, or 30d" Enums(24h,7d,30d) default(24h)
// @Success 200 {object} OperationResponse{data=zone.Stats}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"zone stats","scope":"metrics:read","effect":"read","parameters":{"zone_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/zones/{zone_id}/stats [get]
func getZoneStats(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "zone_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	stats, err := zone.GetStats(ctx, id, input["range"])
	if err != nil {
		return nil, zoneFailure(ctx, "get zone stats", err)
	}
	return stats, nil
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
	certID, err := optionalRecordID(input, "certificate_id")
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

// @ID openflare_domain_cleanup_unlinked
// @Summary Delete all unbound domains in a Zone
// @Description Remove every domain record in the specified Zone that is not bound to a site.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param zone_id path string true "Zone record ID from openflare_zone_list"
// @Success 200 {object} OperationResponse{data=CleanupDomainsResult}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"domain cleanup-unlinked","scope":"sites:write","effect":"write","parameters":{"zone_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/zones/{zone_id}/domains/cleanup-unlinked [post]
func cleanupUnlinkedDomains(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	zoneID, err := recordID(input, "zone_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	res, err := zone.CleanupUnlinkedDomains(ctx, zoneID)
	if err != nil {
		return nil, zoneFailure(ctx, "cleanup unlinked domains", err)
	}
	return CleanupDomainsResult{ZoneID: decimalID(zoneID), DeletedCount: res.DeletedCount, State: savedState}, nil
}

// @ID openflare_site_get
// @Summary Get one website summary and backend target reference
// @Description Read one site's domain bindings, upstream type, and backend target IDs without authentication secrets.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param site_id path string true "Site record ID from openflare_site_list"
// @Success 200 {object} OperationResponse{data=SiteDetail}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"site get","scope":"sites:read","effect":"read","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/sites/{site_id} [get]
func getSite(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "site_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := proxy_route.GetProxyRoute(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get site", err)
	}
	return detailSite(view), nil
}

// @ID openflare_site_create_app
// @Summary Create a compute, pages, or tunnel backed website
// @Description Create a website backed by an Edge Compute project, Pages project, or Tunnel connector instead of direct HTTP upstreams.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body CreateAppSiteBody true "Application-backed website configuration"
// @Success 200 {object} OperationResponse{data=SiteWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"site create-app","scope":"sites:write","effect":"write"}
// @Router /api/v1/automation/sites/app [post]
func createAppSite(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body CreateAppSiteBody
	if err := decodeBodyFields("openflare_site_create_app", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	domains, err := parseRecordIDList(body.DomainRecordIDs, "domain_record_ids must contain positive decimal record ID strings")
	if err != nil {
		return nil, invalidArguments(err)
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	req := proxy_route.Input{
		SiteName: body.SiteName, ZoneDomainIDs: domains, UpstreamType: body.UpstreamType,
		Enabled: enabled, EnableHTTPS: body.EnableHTTPS, RedirectHTTP: body.RedirectHTTP,
		TunnelTargetAddr: body.TunnelTargetAddr, TunnelTargetProtocol: body.TunnelTargetProtocol, TunnelOptionsJSON: body.TunnelOptionsJSON,
	}
	if failure := applyAppTargetIDs(&req, body.ComputeProjectID, body.ComputeRegionID, body.PagesProjectID, body.TunnelID, ""); failure != nil {
		return nil, failure
	}
	view, err := proxy_route.CreateProxyRoute(ctx, req)
	if err != nil {
		return nil, siteFailure(ctx, "create app site", err)
	}
	return SiteWriteResult{Site: summarizeSite(view), State: savedState}, nil
}

// @ID openflare_site_update
// @Summary Update a website's domains and upstream backend
// @Description Replace a site's name, domain bindings (allowing domain unbinding while retaining at least one), and direct/compute/pages/tunnel upstream target while preserving existing TLS/cache/auth/limit settings.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param site_id path string true "Site record ID from openflare_site_list"
// @Param body body UpdateSiteBody true "Updated website routing and upstream configuration"
// @Success 200 {object} OperationResponse{data=SiteWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"site update","scope":"sites:write","effect":"write","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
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
	domains, err := parseRecordIDList(body.DomainRecordIDs, "domain_record_ids must contain positive decimal record ID strings")
	if err != nil {
		return nil, invalidArguments(err)
	}
	current, err := proxy_route.GetProxyRoute(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "load site", err)
	}
	req := proxy_route.Input{
		SiteName: body.SiteName, ZoneDomainIDs: domains, UpstreamType: body.UpstreamType,
		Upstreams: body.Upstreams, OriginHost: body.OriginHost,
		Enabled: body.Enabled, EnableHTTPS: body.EnableHTTPS, RedirectHTTP: body.RedirectHTTP,
		EnableHTTP2: &current.EnableHTTP2, LimitConnPerServer: current.LimitConnPerServer, LimitConnPerIP: current.LimitConnPerIP,
		LimitRate: current.LimitRate, LimitReqPerIP: current.LimitReqPerIP,
		CacheEnabled: current.CacheEnabled, CachePolicy: current.CachePolicy, CacheRules: current.CacheRuleList,
		CustomHeaders: current.CustomHeaderList, BasicAuthEnabled: current.BasicAuthEnabled,
		BasicAuthUsername: current.BasicAuthUsername, BasicAuthPassword: current.BasicAuthPassword,
		TunnelTargetAddr: body.TunnelTargetAddr, TunnelTargetProtocol: body.TunnelTargetProtocol, TunnelOptionsJSON: body.TunnelOptionsJSON,
	}
	if current.SiteAuthTTLHours > 0 {
		ttl := current.SiteAuthTTLHours
		req.SiteAuthTTLHours = &ttl
	}
	if failure := applyAppTargetIDs(&req, body.ComputeProjectID, body.ComputeRegionID, body.PagesProjectID, body.TunnelID, body.OriginID); failure != nil {
		return nil, failure
	}
	view, err := proxy_route.UpdateProxyRoute(ctx, id, req)
	if err != nil {
		return nil, siteFailure(ctx, "update site", err)
	}
	return SiteWriteResult{Site: summarizeSite(view), State: savedState}, nil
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

func applyAppTargetIDs(req *proxy_route.Input, computeID, computeRegionID, pagesID, tunnelID, originID string) *operationError {
	if computeID != "" {
		v, err := strconv.ParseUint(computeID, 10, 63)
		if err != nil || v == 0 {
			return invalidArguments(errors.New("compute_project_id must be a positive decimal record ID"))
		}
		id := uint(v)
		req.ComputeProjectID = &id
	}
	if computeRegionID != "" {
		v, err := strconv.ParseUint(computeRegionID, 10, 63)
		if err != nil {
			return invalidArguments(errors.New("compute_region_id must be a non-negative decimal ID"))
		}
		req.ComputeRegionID = uint(v)
	}
	if pagesID != "" {
		v, err := strconv.ParseUint(pagesID, 10, 63)
		if err != nil || v == 0 {
			return invalidArguments(errors.New("pages_project_id must be a positive decimal record ID"))
		}
		id := uint(v)
		req.PagesProjectID = &id
	}
	if tunnelID != "" {
		v, err := strconv.ParseUint(tunnelID, 10, 63)
		if err != nil || v == 0 {
			return invalidArguments(errors.New("tunnel_id must be a positive decimal record ID"))
		}
		id := uint(v)
		req.TunnelID = &id
	}
	if originID != "" {
		v, err := strconv.ParseUint(originID, 10, 63)
		if err != nil || v == 0 {
			return invalidArguments(errors.New("origin_id must be a positive decimal record ID"))
		}
		id := uint(v)
		req.OriginID = &id
	}
	return nil
}
