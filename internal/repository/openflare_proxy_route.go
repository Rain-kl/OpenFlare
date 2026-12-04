// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// Zone domain binding sentinel errors (shared by proxy_route and zone binding helpers).
var (
	// ErrZoneDomainBoundToAnotherRoute is returned when a domain is already bound to a different route.
	ErrZoneDomainBoundToAnotherRoute = errors.New("zone domain is already bound to another proxy route")
	// ErrZoneDomainNotFound is returned when one or more requested domain IDs do not exist.
	ErrZoneDomainNotFound = errors.New("one or more zone domains do not exist")
)

// WithProxyRouteTx runs fn inside a database transaction for proxy-route multi-step work.
func WithProxyRouteTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return db.DB(ctx).Transaction(fn)
}

// WithProxyRouteContextTx runs fn inside a context-carried transaction during migration to controlplane modules.
func WithProxyRouteContextTx(ctx context.Context, fn func(txCtx context.Context, tx *gorm.DB) error) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		return fn(txCtx, db.DB(txCtx))
	})
}

// ListProxyRoutes 列出全部代理规则。
func ListProxyRoutes(ctx context.Context) ([]*model.ProxyRoute, error) {
	var routes []*model.ProxyRoute
	if err := db.DB(ctx).Order("id desc").Find(&routes).Error; err != nil {
		return nil, err
	}
	return routes, nil
}

// ListProxyRoutesWithDomains reads site configuration and its bindings in bulk.
func ListProxyRoutesWithDomains(ctx context.Context) ([]*model.ProxyRoute, error) {
	var routes []*model.ProxyRoute
	err := db.DB(ctx).Order("id desc").Preload("ZoneDomains", func(query *gorm.DB) *gorm.DB {
		return query.Order("id asc")
	}).Find(&routes).Error
	return routes, err
}

// GetProxyRouteByID 按 ID 查询代理规则。
func GetProxyRouteByID(ctx context.Context, id uint) (*model.ProxyRoute, error) {
	var route model.ProxyRoute
	if err := db.DB(ctx).First(&route, id).Error; err != nil {
		return nil, err
	}
	return &route, nil
}

// ExistsProxyRouteBySiteName reports whether another proxy route already uses siteName.
func ExistsProxyRouteBySiteName(ctx context.Context, siteName string, excludeID uint) (bool, error) {
	var count int64
	query := db.DB(ctx).Model(&model.ProxyRoute{}).Where("site_name = ?", siteName)
	if excludeID != 0 {
		query = query.Where("id <> ?", excludeID)
	}
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// LockProxyRouteTx loads a route with its row lock held for the transaction.
func LockProxyRouteTx(tx *gorm.DB, id uint) (*model.ProxyRoute, error) {
	var route model.ProxyRoute
	if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&route, id).Error; err != nil {
		return nil, err
	}
	return &route, nil
}

// LockZoneDomainTx loads the hostname and binding under a row lock.
func LockZoneDomainTx(tx *gorm.DB, id uint) (*model.ZoneDomain, error) {
	var domain model.ZoneDomain
	if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&domain, id).Error; err != nil {
		return nil, err
	}
	return &domain, nil
}

// BindZoneDomainTx associates a locked hostname without replacing other bindings.
func BindZoneDomainTx(tx *gorm.DB, domain *model.ZoneDomain, routeID uint) error {
	if domain.ProxyRouteID != nil && *domain.ProxyRouteID != routeID {
		return ErrZoneDomainBoundToAnotherRoute
	}
	return tx.Model(domain).Update("proxy_route_id", routeID).Error
}

// UpdateDirectRouteUpstreamsTx persists the upstream fields of a locked route.
func UpdateDirectRouteUpstreamsTx(tx *gorm.DB, route *model.ProxyRoute) error {
	return tx.Model(route).Select("OriginID", "OriginURL", "OriginHost", "Upstreams", "UpdatedAt").Updates(route).Error
}

// CreateProxyRouteRecord 创建代理规则。
func CreateProxyRouteRecord(ctx context.Context, route *model.ProxyRoute) error {
	return CreateProxyRouteRecordTx(db.DB(ctx), route)
}

// CreateProxyRouteRecordTx creates a proxy route within an existing transaction.
func CreateProxyRouteRecordTx(tx *gorm.DB, route *model.ProxyRoute) error {
	return tx.Create(route).Error
}

// UpdateProxyRouteRecord 更新代理规则。
func UpdateProxyRouteRecord(ctx context.Context, route *model.ProxyRoute) error {
	return UpdateProxyRouteRecordTx(db.DB(ctx), route)
}

// UpdateProxyRouteRecordTx updates a proxy route within an existing transaction.
func UpdateProxyRouteRecordTx(tx *gorm.DB, route *model.ProxyRoute) error {
	return tx.Model(&model.ProxyRoute{}).Where("id = ?", route.ID).Updates(proxyRouteUpdateMap(route)).Error
}

// UpdateProxyRouteFieldsTx writes only the selected fields of a locked route.
func UpdateProxyRouteFieldsTx(tx *gorm.DB, route *model.ProxyRoute, fields []string) error {
	return tx.Model(route).Select(fields).Updates(route).Error
}

func proxyRouteUpdateMap(route *model.ProxyRoute) map[string]any {
	return map[string]any{
		"site_name":              route.SiteName,
		"origin_id":              route.OriginID,
		"origin_url":             route.OriginURL,
		"origin_host":            route.OriginHost,
		"upstreams":              route.Upstreams,
		colEnabled:               route.Enabled,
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

// DeleteProxyRouteRecord 删除代理规则。
func DeleteProxyRouteRecord(ctx context.Context, id uint) error {
	return DeleteProxyRouteRecordTx(db.DB(ctx), id)
}

// DeleteProxyRouteRecordTx deletes a proxy route within an existing transaction.
func DeleteProxyRouteRecordTx(tx *gorm.DB, id uint) error {
	return tx.Delete(&model.ProxyRoute{}, id).Error
}

// ClearZoneDomainProxyRouteBindingsTx unbinds every zone domain from a proxy route.
func ClearZoneDomainProxyRouteBindingsTx(tx *gorm.DB, routeID uint) error {
	return tx.Model(&model.ZoneDomain{}).Where("proxy_route_id = ?", routeID).Update("proxy_route_id", nil).Error
}

// ReplaceZoneDomainRouteBindingsTx replaces every ZoneDomain binding for a proxy route
// inside the caller's transaction (with row locks on requested domains).
func ReplaceZoneDomainRouteBindingsTx(tx *gorm.DB, routeID uint, domainIDs []uint) error {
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
	if err := current.Update("proxy_route_id", nil).Error; err != nil {
		return err
	}

	if len(domainIDs) == 0 {
		return nil
	}
	return tx.Model(&model.ZoneDomain{}).Where("id IN ?", domainIDs).Update("proxy_route_id", routeID).Error
}

// ListEnabledProxyRoutesByTunnelID returns enabled tunnel routes bound to a tunnel.
func ListEnabledProxyRoutesByTunnelID(ctx context.Context, tunnelID uint) ([]*model.ProxyRoute, error) {
	var routes []*model.ProxyRoute
	if err := db.DB(ctx).
		Preload("ZoneDomains").
		Where("upstream_type = ? AND tunnel_id = ? AND "+colEnabled+" = ?", "tunnel", tunnelID, true).
		Order("id asc").
		Find(&routes).Error; err != nil {
		return nil, err
	}
	return routes, nil
}

// ListProxyRoutesByTunnelID returns all routes bound to a tunnel regardless of enabled status.
func ListProxyRoutesByTunnelID(ctx context.Context, tunnelID uint) ([]*model.ProxyRoute, error) {
	var routes []*model.ProxyRoute
	if err := db.DB(ctx).
		Preload("ZoneDomains").
		Where("upstream_type = ? AND tunnel_id = ?", "tunnel", tunnelID).
		Order("id asc").
		Find(&routes).Error; err != nil {
		return nil, err
	}
	return routes, nil
}

// DeleteProxyRouteAndUnbind clears domain bindings then deletes the proxy route in one transaction.
func DeleteProxyRouteAndUnbind(ctx context.Context, id uint) error {
	return WithProxyRouteTx(ctx, func(tx *gorm.DB) error {
		if _, err := LockProxyRouteTx(tx, id); err != nil {
			return err
		}
		if err := ClearZoneDomainProxyRouteBindingsTx(tx, id); err != nil {
			return err
		}
		if err := tx.Where("route_id = ?", id).Delete(&model.OpenFlarePoWPolicy{}).Error; err != nil {
			return err
		}
		return DeleteProxyRouteRecordTx(tx, id)
	})
}
