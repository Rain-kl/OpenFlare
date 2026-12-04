// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

func hasProxyRoutesTable(conn *gorm.DB) bool {
	return conn != nil && conn.Migrator().HasTable(&model.OriginProxyRoute{})
}

// ListOrigins lists all origin definitions newest first.
func ListOrigins(ctx context.Context) ([]model.Origin, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var origins []model.Origin
	if err := conn.Order("id desc").Find(&origins).Error; err != nil {
		return nil, err
	}
	return origins, nil
}

// GetOriginByID returns one origin by primary key.
func GetOriginByID(ctx context.Context, id uint) (*model.Origin, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var origin model.Origin
	if err := conn.First(&origin, id).Error; err != nil {
		return nil, err
	}
	return &origin, nil
}

// GetOriginByAddress returns one origin matching a normalized address.
func GetOriginByAddress(ctx context.Context, address string) (*model.Origin, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var origin model.Origin
	if err := conn.Where("address = ?", address).First(&origin).Error; err != nil {
		return nil, err
	}
	return &origin, nil
}

// CreateOriginRecord inserts a new origin record.
func CreateOriginRecord(ctx context.Context, origin *model.Origin) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create(origin).Error
}

// SaveOrigin persists updates to an existing origin record.
func SaveOrigin(ctx context.Context, origin *model.Origin) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Save(origin).Error
}

// DeleteOriginRecord deletes an origin by primary key.
func DeleteOriginRecord(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Delete(&model.Origin{}, id).Error
}

// ListOriginRouteCounts returns proxy-route counts grouped by origin ID.
func ListOriginRouteCounts(ctx context.Context) ([]model.OriginRouteCount, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	if !hasProxyRoutesTable(conn) {
		return nil, nil
	}
	result := make([]model.OriginRouteCount, 0)
	err := conn.Model(&model.OriginProxyRoute{}).
		Select("origin_id, COUNT(*) AS route_count").
		Where("origin_id IS NOT NULL").
		Group("origin_id").
		Scan(&result).Error
	return result, err
}

// ListProxyRoutesByOriginID lists proxy routes associated with originID newest first.
func ListProxyRoutesByOriginID(ctx context.Context, originID uint) ([]model.OriginProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	if !hasProxyRoutesTable(conn) {
		return nil, nil
	}
	var routes []model.OriginProxyRoute
	if err := conn.Where("origin_id = ?", originID).Order("id desc").Find(&routes).Error; err != nil {
		return nil, err
	}
	return routes, nil
}

// ListProxyRoutesByOriginIDAsc lists proxy routes associated with originID ordered oldest first.
func ListProxyRoutesByOriginIDAsc(ctx context.Context, originID uint) ([]model.OriginProxyRoute, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	if !hasProxyRoutesTable(conn) {
		return nil, nil
	}
	var routes []model.OriginProxyRoute
	if err := conn.Where("origin_id = ?", originID).Order("id asc").Find(&routes).Error; err != nil {
		return nil, err
	}
	return routes, nil
}

// UpdateProxyRouteOriginAddress rewrites origin_url and upstreams JSON for one proxy route.
func UpdateProxyRouteOriginAddress(ctx context.Context, routeID uint, originURL, upstreamsJSON string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(&model.OriginProxyRoute{}).
		Where("id = ?", routeID).
		Updates(map[string]any{
			"origin_url": originURL,
			"upstreams":  upstreamsJSON,
		}).Error
}

// CountProxyRoutesByOriginID counts proxy routes referencing originID.
func CountProxyRoutesByOriginID(ctx context.Context, originID uint) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	if !hasProxyRoutesTable(conn) {
		return 0, nil
	}
	var count int64
	if err := conn.Model(&model.OriginProxyRoute{}).Where("origin_id = ?", originID).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}
