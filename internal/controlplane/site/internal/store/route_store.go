// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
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

// ListProxyRoutes lists all proxy routes newest first.
func ListProxyRoutes(ctx context.Context) ([]*model.ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var routes []*model.ProxyRoute
	if err := conn.Order("id desc").Find(&routes).Error; err != nil {
		return nil, err
	}
	return routes, nil
}

// ListProxyRoutesWithDomains reads site configurations with ordered domain bindings.
func ListProxyRoutesWithDomains(ctx context.Context) ([]*model.ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var routes []*model.ProxyRoute
	err := conn.Order("id desc").Preload("ZoneDomains", func(query *gorm.DB) *gorm.DB {
		return query.Order("id asc")
	}).Find(&routes).Error
	return routes, err
}

// ListAllRouteIDs returns all existing proxy route IDs from the primary database.
func ListAllRouteIDs(ctx context.Context) ([]uint, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var ids []uint
	if err := conn.Session(&gorm.Session{}).Model(&model.ProxyRoute{}).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

// ListRoutesSummaryWithDomains lists route IDs, site names, and sorted hostnames.
func ListRoutesSummaryWithDomains(ctx context.Context, filterIDs []uint, allRoutes bool) ([]model.ProxyRoute, error) {
	if !allRoutes && len(filterIDs) == 0 {
		return []model.ProxyRoute{}, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	query := conn.Session(&gorm.Session{}).Model(&model.ProxyRoute{}).Select("id", "site_name").
		Preload("ZoneDomains", func(tx *gorm.DB) *gorm.DB {
			return tx.Select(colProxyRouteID, "domain").Order("domain ASC")
		}).Order("site_name ASC").Order("id ASC")
	if !allRoutes {
		query = query.Where("id IN ?", filterIDs)
	}
	var routes []model.ProxyRoute
	if err := query.Find(&routes).Error; err != nil {
		return nil, err
	}
	return routes, nil
}

// GetProxyRouteByID loads one proxy route by primary key.
func GetProxyRouteByID(ctx context.Context, id uint) (*model.ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var route model.ProxyRoute
	if err := conn.First(&route, id).Error; err != nil {
		return nil, err
	}
	return &route, nil
}

// GetOriginProxyRouteByID returns an origin proxy route projection by ID when the table exists.
func GetOriginProxyRouteByID(ctx context.Context, id uint) (*model.OriginProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	if !hasProxyRoutesTable(conn) {
		return nil, gorm.ErrRecordNotFound
	}
	var route model.OriginProxyRoute
	if err := conn.First(&route, id).Error; err != nil {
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
	query := conn.Model(&model.ProxyRoute{}).Where("site_name = ?", siteName)
	if excludeID != 0 {
		query = query.Where("id <> ?", excludeID)
	}
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// LockRoute loads a route with its row lock held for the current transaction.
func LockRoute(ctx context.Context, id uint) (*model.ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var route model.ProxyRoute
	if err := conn.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&route, id).Error; err != nil {
		return nil, err
	}
	return &route, nil
}

// LockZoneDomain loads a zone domain under an update row lock.
func LockZoneDomain(ctx context.Context, id uint) (*model.ZoneDomain, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var domain model.ZoneDomain
	if err := conn.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&domain, id).Error; err != nil {
		return nil, err
	}
	return &domain, nil
}

// BindZoneDomain associates a locked hostname with routeID without replacing other bindings.
func BindZoneDomain(ctx context.Context, domain *model.ZoneDomain, routeID uint) error {
	if domain.ProxyRouteID != nil && *domain.ProxyRouteID != routeID {
		return ErrZoneDomainBoundToAnotherRoute
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(domain).Update(colProxyRouteID, routeID).Error
}

// UpdateDirectRouteUpstreams persists the upstream fields of a locked direct route.
func UpdateDirectRouteUpstreams(ctx context.Context, route *model.ProxyRoute) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(route).Select("OriginID", "OriginURL", "OriginHost", "Upstreams", "UpdatedAt").Updates(route).Error
}

// CreateProxyRouteRecord inserts a proxy route record.
func CreateProxyRouteRecord(ctx context.Context, route *model.ProxyRoute) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create(route).Error
}

// UpdateProxyRouteRecord updates all mutable configuration fields of a proxy route.
func UpdateProxyRouteRecord(ctx context.Context, route *model.ProxyRoute) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(&model.ProxyRoute{}).Where("id = ?", route.ID).Updates(proxyRouteUpdateMap(route)).Error
}

// UpdateProxyRouteFields writes only the selected struct fields of a locked route.
func UpdateProxyRouteFields(ctx context.Context, route *model.ProxyRoute, fields []string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(route).Select(fields).Updates(route).Error
}

func proxyRouteUpdateMap(route *model.ProxyRoute) map[string]any {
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
		"custom_headers":         route.CustomHeaders,
		"basic_auth_enabled":     route.BasicAuthEnabled,
		"basic_auth_username":    route.BasicAuthUsername,
		"basic_auth_password":    route.BasicAuthPassword,
		"site_auth_ttl_hours":    route.SiteAuthTTLHours,
		"site_auth_key":          route.SiteAuthKey,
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
		var requested []model.ZoneDomain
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

		current := tx.Model(&model.ZoneDomain{}).Where("proxy_route_id = ?", routeID)
		if len(domainIDs) > 0 {
			current = current.Where("id NOT IN ?", domainIDs)
		}
		if err := current.Update(colProxyRouteID, nil).Error; err != nil {
			return err
		}

		if len(domainIDs) == 0 {
			return nil
		}
		return tx.Model(&model.ZoneDomain{}).Where("id IN ?", domainIDs).Update(colProxyRouteID, routeID).Error
	})
}

// ListEnabledProxyRoutesByTunnelID returns enabled tunnel routes bound to tunnelID.
func ListEnabledProxyRoutesByTunnelID(ctx context.Context, tunnelID uint) ([]*model.ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var routes []*model.ProxyRoute
	if err := conn.Preload("ZoneDomains").
		Where("upstream_type = ? AND tunnel_id = ? AND "+colRouteEnabled+" = ?", "tunnel", tunnelID, true).
		Order("id asc").
		Find(&routes).Error; err != nil {
		return nil, err
	}
	return routes, nil
}

// ListProxyRoutesByTunnelID returns all routes bound to tunnelID regardless of enabled status.
func ListProxyRoutesByTunnelID(ctx context.Context, tunnelID uint) ([]*model.ProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var routes []*model.ProxyRoute
	if err := conn.Preload("ZoneDomains").
		Where("upstream_type = ? AND tunnel_id = ?", "tunnel", tunnelID).
		Order("id asc").
		Find(&routes).Error; err != nil {
		return nil, err
	}
	return routes, nil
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
		if err := tx.Model(&model.ZoneDomain{}).Where("proxy_route_id = ?", id).Update(colProxyRouteID, nil).Error; err != nil {
			return err
		}
		if err := cleanup(txCtx, id); err != nil {
			return err
		}
		return tx.Delete(&model.ProxyRoute{}, id).Error
	})
}
