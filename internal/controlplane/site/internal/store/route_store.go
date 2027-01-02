// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	colRouteEnabled = "enabled"
	colProxyRouteID = "proxy_route_id"
	colTunnelID     = "tunnel_id"
)

// Zone domain binding sentinel errors.
var (
	// ErrZoneDomainBoundToAnotherRoute is returned when a domain is already bound to a different route.
	ErrZoneDomainBoundToAnotherRoute = errors.New("zone domain is already bound to another proxy route")
	// ErrZoneDomainNotFound is returned when one or more requested domain IDs do not exist.
	ErrZoneDomainNotFound = errors.New("one or more zone domains do not exist")
)

// EnabledSite is the public identity of a configured route, never its origin or credentials.
type EnabledSite struct {
	ID       uint64
	SiteName string
}

// ListEnabledSites reads at most limit enabled site identities from the primary.
func ListEnabledSites(ctx context.Context, limit int) ([]EnabledSite, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []EnabledSite
	err := conn.Model(&proxyRouteRow{}).Select("id", "site_name").Where("enabled = ?", true).Order("id ASC").Limit(limit).Scan(&rows).Error
	return rows, err
}

// ListProxyRoutes lists all proxy routes newest first.
func ListProxyRoutes(ctx context.Context) ([]*ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var routes []*proxyRouteRow
	if err := conn.Order("id desc").Find(&routes).Error; err != nil {
		return nil, err
	}
	return routeViews(routes), nil
}

// ListProxyRoutesWithDomains reads site configurations with ordered domain bindings.
func ListProxyRoutesWithDomains(ctx context.Context) ([]*ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var routes []*proxyRouteRow
	err := conn.Order("id desc").Preload("ZoneDomains", func(query *gorm.DB) *gorm.DB {
		return routeDomainsTable(query).Order("id asc")
	}).Find(&routes).Error
	return routeViews(routes), err
}

// ListAllRouteIDs returns all existing proxy route IDs from the primary database.
func ListAllRouteIDs(ctx context.Context) ([]uint, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var ids []uint
	if err := conn.Session(&gorm.Session{}).Model(&proxyRouteRow{}).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

// ListRoutesSummaryWithDomains lists route IDs, site names, and sorted hostnames.
func ListRoutesSummaryWithDomains(ctx context.Context, filterIDs []uint, allRoutes bool) ([]*ProxyRoute, error) {
	if !allRoutes && len(filterIDs) == 0 {
		return []*ProxyRoute{}, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	query := conn.Session(&gorm.Session{}).Model(&proxyRouteRow{}).Select("id", "site_name").
		Preload("ZoneDomains", func(tx *gorm.DB) *gorm.DB {
			return routeDomainsTable(tx).Select(colProxyRouteID, "domain").Order("domain ASC")
		}).Order("site_name ASC").Order("id ASC")
	if !allRoutes {
		query = query.Where("id IN ?", filterIDs)
	}
	var routes []*proxyRouteRow
	if err := query.Find(&routes).Error; err != nil {
		return nil, err
	}
	return routeViews(routes), nil
}

// GetProxyRouteByID loads one proxy route by primary key.
func GetProxyRouteByID(ctx context.Context, id uint) (*ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var route proxyRouteRow
	if err := conn.First(&route, id).Error; err != nil {
		return nil, err
	}
	return (*ProxyRoute)(&route), nil
}

// GetOriginProxyRouteByID returns an origin proxy route projection by ID when the table exists.
func GetOriginProxyRouteByID(ctx context.Context, id uint) (*OriginProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	if !hasProxyRoutesTable(conn) {
		return nil, gorm.ErrRecordNotFound
	}
	var route OriginProxyRoute
	if err := conn.Model(&originProxyRouteRow{}).First(&route, id).Error; err != nil {
		return nil, err
	}
	return &route, nil
}

// ExistsProxyRouteBySiteName reports whether another proxy route already uses siteName.
func ExistsProxyRouteBySiteName(ctx context.Context, siteName string, excludeID uint) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	var count int64
	query := conn.Model(&proxyRouteRow{}).Where("site_name = ?", siteName)
	if excludeID != 0 {
		query = query.Where("id <> ?", excludeID)
	}
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// HasSiteOIDCRoutes reports whether any route (enabled or disabled) references an OIDC source.
func HasSiteOIDCRoutes(ctx context.Context) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	var id uint
	err := conn.Model(&proxyRouteRow{}).Select("id").Where("site_oidc_source_id > 0").Limit(1).Take(&id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

// LockRoute loads a route with its row lock held for the current transaction.
func LockRoute(ctx context.Context, id uint) (*ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var route proxyRouteRow
	if err := conn.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&route, id).Error; err != nil {
		return nil, err
	}
	return (*ProxyRoute)(&route), nil
}

// LockZoneDomain loads a zone domain under an update row lock.
func LockZoneDomain(ctx context.Context, id uint) (*ZoneDomain, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var domain ZoneDomain
	if err := conn.Model(&zoneDomainRow{}).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&domain, id).Error; err != nil {
		return nil, err
	}
	return &domain, nil
}

// BindZoneDomain associates a locked hostname with routeID without replacing other bindings.
func BindZoneDomain(ctx context.Context, domain *ZoneDomain, routeID uint) error {
	if domain.ProxyRouteID != nil && *domain.ProxyRouteID != routeID {
		return ErrZoneDomainBoundToAnotherRoute
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model((*zoneDomainRow)(domain)).Update(colProxyRouteID, routeID).Error
}

// UpdateDirectRouteUpstreams persists the upstream fields of a locked direct route.
func UpdateDirectRouteUpstreams(ctx context.Context, route *ProxyRoute) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model((*proxyRouteRow)(route)).Select("OriginID", "OriginURL", "OriginHost", "Upstreams", "UpdatedAt").Updates((*proxyRouteRow)(route)).Error
}

// CreateProxyRouteRecord inserts a proxy route record.
func CreateProxyRouteRecord(ctx context.Context, route *ProxyRoute) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create((*proxyRouteRow)(route)).Error
}

// UpdateProxyRouteRecord refuses to overwrite a concurrent session policy change.
func UpdateProxyRouteRecord(ctx context.Context, route *ProxyRoute, previousAuthKey string) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	result := conn.Model(&proxyRouteRow{}).Where("id = ? AND site_auth_key = ?", route.ID, previousAuthKey).
		Updates(proxyRouteUpdateMap(route))
	return result.RowsAffected != 0, result.Error
}

// RecordCachePurge assigns a per-route sequence and records a replayable purge before broadcast.
func RecordCachePurge(ctx context.Context, cmd protocol.CachePurgeCommand) (uint64, error) {
	var state struct {
		CachePurgeGeneration uint64
		CachePurgeHistory    []protocol.CachePurgeCommand `gorm:"serializer:json"`
	}
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		conn := db.DB(txCtx)
		if conn == nil {
			return db.ErrDatabaseNotInitialized
		}
		// The increment takes the write lock before reading history on both databases.
		res := conn.Model(&proxyRouteRow{}).
			Where("id = ?", cmd.RouteID).
			UpdateColumn("cache_purge_generation", gorm.Expr("cache_purge_generation + 1"))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := conn.Model(&proxyRouteRow{}).Select("cache_purge_generation", "cache_purge_history").
			Where("id = ?", cmd.RouteID).Take(&state).Error; err != nil {
			return err
		}
		cmd.Generation = state.CachePurgeGeneration
		// Never store query parameters. Replay invalidates all variants of that path.
		cmd.Target, _, cmd.PathOnly = strings.Cut(cmd.Target, "?")
		history := state.CachePurgeHistory
		const replayLimit = 16
		if (cmd.Mode == protocol.CachePurgeModeSite && cmd.Host == "") || len(cmd.Target) > 4096 {
			// Oversized targets are sent live but replayed as route purges.
			history = nil
			cmd.Host, cmd.Mode, cmd.Target, cmd.PathOnly = "", protocol.CachePurgeModeSite, "", false
		} else if len(history) >= replayLimit {
			history = history[len(history)-replayLimit+1:]
		}
		raw, err := json.Marshal(append(history, cmd))
		if err != nil {
			return err
		}
		return conn.Model(&proxyRouteRow{}).Where("id = ?", cmd.RouteID).
			UpdateColumn("cache_purge_history", string(raw)).Error
	})
	return state.CachePurgeGeneration, err
}

// UpdateProxyRouteFields writes only the selected struct fields of a locked route.
func UpdateProxyRouteFields(ctx context.Context, route *ProxyRoute, fields []string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model((*proxyRouteRow)(route)).Select(fields).Updates((*proxyRouteRow)(route)).Error
}

func proxyRouteUpdateMap(route *ProxyRoute) map[string]any {
	return map[string]any{
		"site_name":              route.SiteName,
		"origin_id":              route.OriginID,
		"origin_url":             route.OriginURL,
		"origin_host":            route.OriginHost,
		"upstreams":              route.Upstreams,
		colRouteEnabled:          route.Enabled,
		"enable_https":           route.EnableHTTPS,
		"redirect_http":          route.RedirectHTTP,
		"limit_conn_per_server":  route.LimitConnPerServer,
		"limit_conn_per_ip":      route.LimitConnPerIP,
		"limit_rate":             route.LimitRate,
		"limit_req_per_ip":       route.LimitReqPerIP,
		"cache_enabled":          route.CacheEnabled,
		"cache_policy":           route.CachePolicy,
		"cache_rules":            route.CacheRules,
		"cache_share_scope":      route.CacheShareScope,
		"cache_public_paths":     route.CachePublicPaths,
		"cache_exclude_paths":    route.CacheExcludePaths,
		"cache_advanced_json":    route.CacheAdvancedJSON,
		"custom_headers":         route.CustomHeaders,
		"basic_auth_enabled":     route.BasicAuthEnabled,
		"basic_auth_username":    route.BasicAuthUsername,
		"basic_auth_password":    route.BasicAuthPassword,
		"site_auth_ttl_hours":    route.SiteAuthTTLHours,
		"site_auth_key":          route.SiteAuthKey,
		"site_oidc_source_id":    route.SiteOIDCSourceID,
		"site_oidc_issuer":       route.SiteOIDCIssuer,
		"site_oidc_subjects":     route.SiteOIDCSubjects,
		"site_oidc_emails":       route.SiteOIDCEmails,
		"upstream_type":          route.UpstreamType,
		colTunnelID:              route.TunnelID,
		"tunnel_target_addr":     route.TunnelTargetAddr,
		"tunnel_target_protocol": route.TunnelTargetProtocol,
		"tunnel_options_json":    route.TunnelOptionsJSON,
		"pages_project_id":       route.PagesProjectID,
		"compute_project_id":     route.ComputeProjectID,
		"compute_region_id":      route.ComputeRegionID,
	}
}

// ReplaceZoneDomainRouteBindings atomically replaces every ZoneDomain binding for routeID.
func ReplaceZoneDomainRouteBindings(ctx context.Context, routeID uint, domainIDs []uint) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if tx == nil {
			return db.ErrDatabaseNotInitialized
		}
		var requested []zoneDomainRow
		if len(domainIDs) > 0 {
			if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
				Where("id IN ?", domainIDs).
				Find(&requested).Error; err != nil {
				return err
			}
			if len(requested) != len(uniqueZoneDomainIDs(domainIDs)) {
				return ErrZoneDomainNotFound
			}
			for _, domain := range requested {
				if domain.ProxyRouteID != nil && *domain.ProxyRouteID != routeID {
					return ErrZoneDomainBoundToAnotherRoute
				}
			}
		}

		current := tx.Model(&zoneDomainRow{}).Where("proxy_route_id = ?", routeID)
		if len(domainIDs) > 0 {
			current = current.Where("id NOT IN ?", domainIDs)
		}
		if err := current.Update(colProxyRouteID, nil).Error; err != nil {
			return err
		}

		if len(domainIDs) == 0 {
			return nil
		}
		return tx.Model(&zoneDomainRow{}).Where("id IN ?", domainIDs).Update(colProxyRouteID, routeID).Error
	})
}

// ListEnabledProxyRoutesByTunnelID returns enabled tunnel routes bound to tunnelID.
func ListEnabledProxyRoutesByTunnelID(ctx context.Context, tunnelID uint) ([]*ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var routes []*proxyRouteRow
	if err := conn.Preload("ZoneDomains", routeDomainsTable).
		Where("upstream_type = ? AND tunnel_id = ? AND "+colRouteEnabled+" = ?", "tunnel", tunnelID, true).
		Order("id asc").
		Find(&routes).Error; err != nil {
		return nil, err
	}
	return routeViews(routes), nil
}

// ListProxyRoutesByTunnelID returns all routes bound to tunnelID regardless of enabled status.
func ListProxyRoutesByTunnelID(ctx context.Context, tunnelID uint) ([]*ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var routes []*proxyRouteRow
	if err := conn.Preload("ZoneDomains", routeDomainsTable).
		Where("upstream_type = ? AND tunnel_id = ?", "tunnel", tunnelID).
		Order("id asc").
		Find(&routes).Error; err != nil {
		return nil, err
	}
	return routeViews(routes), nil
}

// DeleteRouteAndUnbindWithCleanup locks a route, clears domain bindings, runs dependent cleanup, and deletes the route.
func DeleteRouteAndUnbindWithCleanup(
	ctx context.Context,
	id uint,
	cleanup func(txCtx context.Context, routeID uint) error,
) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if _, err := LockRoute(txCtx, id); err != nil {
			return err
		}
		tx := db.DB(txCtx)
		if err := tx.Model(&zoneDomainRow{}).Where("proxy_route_id = ?", id).Update(colProxyRouteID, nil).Error; err != nil {
			return err
		}
		if err := cleanup(txCtx, id); err != nil {
			return err
		}
		return tx.Delete(&proxyRouteRow{}, id).Error
	})
}

// routeDomainsTable binds the route association to the table owned by the site store.
func routeDomainsTable(query *gorm.DB) *gorm.DB {
	return query.Table((zoneDomainRow{}).TableName())
}

func routeViews(rows []*proxyRouteRow) []*ProxyRoute {
	if rows == nil {
		return nil
	}
	routes := make([]*ProxyRoute, len(rows))
	for i, row := range rows {
		routes[i] = (*ProxyRoute)(row)
	}
	return routes
}
