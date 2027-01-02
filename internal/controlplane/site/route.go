// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package site

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/site/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// ProxyRoute describes data owned by the site module.
type ProxyRoute = store.ProxyRoute

var (
	// ErrZoneDomainBoundToAnotherRoute is returned when a domain is already bound to a different route.
	ErrZoneDomainBoundToAnotherRoute = store.ErrZoneDomainBoundToAnotherRoute
	// ErrZoneDomainNotFound is returned when one or more requested domain IDs do not exist.
	ErrZoneDomainNotFound = store.ErrZoneDomainNotFound
)

// EnabledSite identifies an enabled route without its sensitive configuration.
type EnabledSite = store.EnabledSite

// ListEnabledSites provides a bounded inventory to administrator dashboards.
func ListEnabledSites(ctx context.Context, limit int) ([]EnabledSite, error) {
	return store.ListEnabledSites(ctx, limit)
}

// ListProxyRoutes lists all proxy routes newest first.
func ListProxyRoutes(ctx context.Context) ([]*ProxyRoute, error) {
	return store.ListProxyRoutes(ctx)
}

// ListProxyRoutesWithDomains reads site configurations with ordered domain bindings.
func ListProxyRoutesWithDomains(ctx context.Context) ([]*ProxyRoute, error) {
	return store.ListProxyRoutesWithDomains(ctx)
}

// ListAllRouteIDs returns all existing proxy route IDs from the primary database.
func ListAllRouteIDs(ctx context.Context) ([]uint, error) {
	return store.ListAllRouteIDs(ctx)
}

// ListRoutesSummaryWithDomains lists route IDs, site names, and sorted hostnames.
func ListRoutesSummaryWithDomains(ctx context.Context, filterIDs []uint, allRoutes bool) ([]*ProxyRoute, error) {
	return store.ListRoutesSummaryWithDomains(ctx, filterIDs, allRoutes)
}

// GetProxyRouteByID loads one proxy route by primary key.
func GetProxyRouteByID(ctx context.Context, id uint) (*ProxyRoute, error) {
	return store.GetProxyRouteByID(ctx, id)
}

// GetOriginProxyRouteByID returns an origin proxy route projection by ID when the table exists.
func GetOriginProxyRouteByID(ctx context.Context, id uint) (*OriginProxyRoute, error) {
	return store.GetOriginProxyRouteByID(ctx, id)
}

// ExistsProxyRouteBySiteName reports whether another proxy route already uses siteName.
func ExistsProxyRouteBySiteName(ctx context.Context, siteName string, excludeID uint) (bool, error) {
	return store.ExistsProxyRouteBySiteName(ctx, siteName, excludeID)
}

// HasSiteOIDCRoutes reports whether any route (enabled or disabled) references an OIDC source.
func HasSiteOIDCRoutes(ctx context.Context) (bool, error) {
	return store.HasSiteOIDCRoutes(ctx)
}

// LockRoute loads a route with its row lock held for the current transaction.
func LockRoute(ctx context.Context, id uint) (*ProxyRoute, error) {
	return store.LockRoute(ctx, id)
}

// LockZoneDomain loads a zone domain under an update row lock.
func LockZoneDomain(ctx context.Context, id uint) (*ZoneDomain, error) {
	return store.LockZoneDomain(ctx, id)
}

// BindZoneDomain associates a locked hostname with routeID without replacing other bindings.
func BindZoneDomain(ctx context.Context, domain *ZoneDomain, routeID uint) error {
	return store.BindZoneDomain(ctx, domain, routeID)
}

// UpdateDirectRouteUpstreams persists the upstream fields of a locked direct route.
func UpdateDirectRouteUpstreams(ctx context.Context, route *ProxyRoute) error {
	return store.UpdateDirectRouteUpstreams(ctx, route)
}

// CreateProxyRouteRecord inserts a proxy route record.
func CreateProxyRouteRecord(ctx context.Context, route *ProxyRoute) error {
	return store.CreateProxyRouteRecord(ctx, route)
}

// UpdateProxyRouteRecord returns false if the route changed its session policy or was removed.
func UpdateProxyRouteRecord(ctx context.Context, route *ProxyRoute, previousAuthKey string) (bool, error) {
	return store.UpdateProxyRouteRecord(ctx, route, previousAuthKey)
}

// RecordCachePurge assigns a per-route sequence and records a replayable purge before broadcast.
func RecordCachePurge(ctx context.Context, cmd protocol.CachePurgeCommand) (uint64, error) {
	return store.RecordCachePurge(ctx, cmd)
}

// UpdateProxyRouteFields writes only the selected struct fields of a locked route.
func UpdateProxyRouteFields(ctx context.Context, route *ProxyRoute, fields []string) error {
	return store.UpdateProxyRouteFields(ctx, route, fields)
}

// ReplaceZoneDomainRouteBindings atomically replaces every ZoneDomain binding for routeID.
func ReplaceZoneDomainRouteBindings(ctx context.Context, routeID uint, domainIDs []uint) error {
	return store.ReplaceZoneDomainRouteBindings(ctx, routeID, domainIDs)
}

// ListEnabledProxyRoutesByTunnelID returns enabled tunnel routes bound to tunnelID.
func ListEnabledProxyRoutesByTunnelID(ctx context.Context, tunnelID uint) ([]*ProxyRoute, error) {
	return store.ListEnabledProxyRoutesByTunnelID(ctx, tunnelID)
}

// ListProxyRoutesByTunnelID returns all routes bound to tunnelID regardless of enabled status.
func ListProxyRoutesByTunnelID(ctx context.Context, tunnelID uint) ([]*ProxyRoute, error) {
	return store.ListProxyRoutesByTunnelID(ctx, tunnelID)
}

// DeleteRouteAndUnbindWithCleanup clears domain bindings, runs dependent cleanup, and deletes a route atomically.
func DeleteRouteAndUnbindWithCleanup(
	ctx context.Context,
	id uint,
	cleanup func(txCtx context.Context, routeID uint) error,
) error {
	return store.DeleteRouteAndUnbindWithCleanup(ctx, id, cleanup)
}
