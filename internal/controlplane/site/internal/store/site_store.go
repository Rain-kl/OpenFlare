// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store isolates site and route persistence queries inside internal/controlplane/site.
package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

// ComputeBindingRow represents a distinct enabled compute project and region referenced by site routes.
type ComputeBindingRow struct {
	ProjectID uint `gorm:"column:project_id"`
	RegionID  uint `gorm:"column:region_id"`
}

// ListEnabledComputeBindings loads enabled compute site bindings for projectIDs.
func ListEnabledComputeBindings(ctx context.Context, projectIDs []uint) ([]ComputeBindingRow, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []ComputeBindingRow
	err := conn.Table("of_proxy_routes").
		Select("DISTINCT compute_project_id AS project_id, compute_region_id AS region_id").
		Where("upstream_type = ? AND enabled = ? AND compute_project_id IN ?", "compute", true, projectIDs).
		Scan(&rows).Error
	return rows, err
}

// CountRoutesByComputeProject counts site proxy routes referencing projectID within the active transaction.
func CountRoutesByComputeProject(ctx context.Context, projectID uint) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	var count int64
	err := conn.Table("of_proxy_routes").Where("compute_project_id = ?", projectID).Count(&count).Error
	return count, err
}

// CountRoutesByPagesProject counts all references, including disabled routes.
func CountRoutesByPagesProject(ctx context.Context, projectID uint) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	if !conn.Migrator().HasTable("of_proxy_routes") {
		return 0, nil
	}
	var count int64
	err := conn.Table("of_proxy_routes").Where("pages_project_id = ?", projectID).Count(&count).Error
	return count, err
}

// CountRoutesByTunnelID counts proxy routes referencing tunnelID.
func CountRoutesByTunnelID(ctx context.Context, tunnelID uint) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	var count int64
	err := conn.Table("of_proxy_routes").Where("tunnel_id = ?", tunnelID).Count(&count).Error
	return count, err
}

// SnapshotRoute contains only route fields consumed by the site compiler.
type SnapshotRoute struct {
	ID                   uint
	SiteName             string
	OriginURL            string
	OriginHost           string
	Upstreams            string
	Enabled              bool
	EnableHTTPS          bool `gorm:"column:enable_https"`
	EnableHTTP2          bool
	RedirectHTTP         bool
	LimitConnPerServer   int
	LimitConnPerIP       int
	LimitRate            string
	LimitReqPerIP        string
	PerformanceJSON      string
	CacheEnabled         bool
	CachePolicy          string
	CacheRules           string
	CacheShareScope      string
	CachePublicPaths     string
	CacheExcludePaths    string
	CachePurgeGeneration uint64
	CachePurgeHistory    string
	CacheAdvancedJSON    string
	CustomHeaders        string
	BasicAuthEnabled     bool
	BasicAuthUsername    string
	BasicAuthPassword    string
	SiteAuthTTLHours     int
	SiteAuthKey          string
	SiteOIDCSourceID     uint64 `gorm:"column:site_oidc_source_id"`
	UpstreamType         string
	TunnelID             *uint
	TunnelTargetAddr     string
	TunnelTargetProtocol string
	PagesProjectID       *uint
	ComputeRegionID      uint
	ComputeProjectID     *uint
	Domains              []SnapshotDomain `gorm:"-"`
}

// SnapshotDomain contains the ordered hostname and certificate binding.
type SnapshotDomain struct {
	ProxyRouteID uint
	Domain       string
	CertID       *uint
}

// ListSnapshotRoutes loads enabled routes and their domain bindings in batches.
func ListSnapshotRoutes(ctx context.Context) ([]SnapshotRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var routes []SnapshotRoute
	if err := conn.Session(&gorm.Session{}).Model(&proxyRouteRow{}).
		Select("of_proxy_routes.*, NULLIF(p.settings_json, '{}') AS performance_json").
		Joins("LEFT JOIN of_site_performance_policies p ON p.id = of_proxy_routes.performance_policy_id").
		Where("enabled = ?", true).Order("of_proxy_routes.id asc").Find(&routes).Error; err != nil {
		return nil, err
	}
	if len(routes) == 0 {
		return routes, nil
	}
	indexByID := make(map[uint]int, len(routes))
	ids := make([]uint, len(routes))
	for i, route := range routes {
		indexByID[route.ID] = i
		ids[i] = route.ID
	}
	var domains []SnapshotDomain
	if err := conn.Model(&zoneDomainRow{}).Select("proxy_route_id", "domain", "cert_id").
		Where("proxy_route_id IN ?", ids).Order("id asc").Find(&domains).Error; err != nil {
		return nil, err
	}
	for _, domain := range domains {
		if i, found := indexByID[domain.ProxyRouteID]; found {
			routes[i].Domains = append(routes[i].Domains, domain)
		}
	}
	return routes, nil
}
