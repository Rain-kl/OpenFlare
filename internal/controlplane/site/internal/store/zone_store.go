// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"slices"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// ListZones returns all zones ordered by domain ascending.
func ListZones(ctx context.Context) ([]Zone, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var zones []Zone
	if err := conn.Model(&zoneRow{}).Order("domain asc").Find(&zones).Error; err != nil {
		return nil, err
	}
	return zones, nil
}

// GetZoneByID returns a zone by primary key.
func GetZoneByID(ctx context.Context, id uint) (*Zone, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var zone Zone
	if err := conn.Model(&zoneRow{}).First(&zone, id).Error; err != nil {
		return nil, err
	}
	return &zone, nil
}

// CreateZone creates a zone record.
func CreateZone(ctx context.Context, zone *Zone) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create((*zoneRow)(zone)).Error
}

// SaveZone persists zone updates.
func SaveZone(ctx context.Context, zone *Zone) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Save((*zoneRow)(zone)).Error
}

// DeleteZone deletes a zone by primary key.
func DeleteZone(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Delete(&zoneRow{}, id).Error
}

// ListZoneDomainCounts returns per-zone domain counts for list cards.
func ListZoneDomainCounts(ctx context.Context) ([]ZoneDomainCount, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []ZoneDomainCount
	if err := conn.Model(&zoneDomainRow{}).
		Select("zone_id, count(*) as count").
		Group("zone_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListZoneDomainsByZoneID returns domains under a zone ordered by domain ascending.
func ListZoneDomainsByZoneID(ctx context.Context, zoneID uint) ([]ZoneDomain, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var domains []ZoneDomain
	if err := conn.Model(&zoneDomainRow{}).Where("zone_id = ?", zoneID).Order("domain asc").Find(&domains).Error; err != nil {
		return nil, err
	}
	return domains, nil
}

// ListUnlinkedZoneDomainsByZoneID returns domains under a zone not bound to any proxy route.
func ListUnlinkedZoneDomainsByZoneID(ctx context.Context, zoneID uint) ([]ZoneDomain, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var domains []ZoneDomain
	if err := conn.Model(&zoneDomainRow{}).Where("zone_id = ? AND proxy_route_id IS NULL", zoneID).Order("domain asc").Find(&domains).Error; err != nil {
		return nil, err
	}
	return domains, nil
}

// CountZoneDomainsByZoneID counts domains under a zone.
func CountZoneDomainsByZoneID(ctx context.Context, zoneID uint) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	var count int64
	if err := conn.Model(&zoneDomainRow{}).Where("zone_id = ?", zoneID).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// GetZoneDomainByID returns a ZoneDomain by primary key.
func GetZoneDomainByID(ctx context.Context, id uint) (*ZoneDomain, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var item ZoneDomain
	if err := conn.Model(&zoneDomainRow{}).First(&item, id).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// GetZoneDomainByZoneAndID returns a domain scoped to a zone.
func GetZoneDomainByZoneAndID(ctx context.Context, zoneID, id uint) (*ZoneDomain, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var item ZoneDomain
	if err := conn.Model(&zoneDomainRow{}).Where("id = ? AND zone_id = ?", id, zoneID).First(&item).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// CreateZoneDomain creates a zone domain record.
func CreateZoneDomain(ctx context.Context, domain *ZoneDomain) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create((*zoneDomainRow)(domain)).Error
}

// SaveZoneDomain persists zone domain updates.
func SaveZoneDomain(ctx context.Context, domain *ZoneDomain) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Save((*zoneDomainRow)(domain)).Error
}

// ListZoneDomainsByRouteID returns the domains bound to a proxy route.
func ListZoneDomainsByRouteID(ctx context.Context, routeID uint) ([]ZoneDomain, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var domains []ZoneDomain
	if err := conn.Model(&zoneDomainRow{}).Where("proxy_route_id = ?", routeID).Order("id asc").Find(&domains).Error; err != nil {
		return nil, err
	}
	return domains, nil
}

// ListZoneDomainsByIDs returns explicit domains in the requested ID order.
func ListZoneDomainsByIDs(ctx context.Context, domainIDs []uint) ([]ZoneDomain, error) {
	if len(domainIDs) == 0 {
		return []ZoneDomain{}, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var domains []ZoneDomain
	if err := conn.Model(&zoneDomainRow{}).Where("id IN ?", domainIDs).Find(&domains).Error; err != nil {
		return nil, err
	}
	byID := make(map[uint]ZoneDomain, len(domains))
	for _, domain := range domains {
		byID[domain.ID] = domain
	}
	ordered := make([]ZoneDomain, 0, len(domainIDs))
	for _, id := range domainIDs {
		domain, ok := byID[id]
		if !ok {
			return nil, ErrZoneDomainNotFound
		}
		ordered = append(ordered, domain)
	}
	return ordered, nil
}

// CountZoneDomainsByCertificateID counts zone domains referencing certificateID.
func CountZoneDomainsByCertificateID(ctx context.Context, certificateID uint) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	var count int64
	err := conn.Model(&zoneDomainRow{}).Where("cert_id = ?", certificateID).Count(&count).Error
	return count, err
}

// CountZoneDomainsByIDs counts how many of domainIDs currently exist.
func CountZoneDomainsByIDs(ctx context.Context, domainIDs []uint) (int64, error) {
	if len(domainIDs) == 0 {
		return 0, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	var total int64
	const domainIDBatchSize = 500
	for ids := range slices.Chunk(uniqueZoneDomainIDs(domainIDs), domainIDBatchSize) {
		var count int64
		if err := conn.Model(&zoneDomainRow{}).Where("id IN ?", ids).Count(&count).Error; err != nil {
			return 0, err
		}
		total += count
	}
	return total, nil
}

// ListZoneDomains returns zone domains ordered by domain.
func ListZoneDomains(ctx context.Context) ([]ZoneDomain, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var items []ZoneDomain
	err := conn.Model(&zoneDomainRow{}).Order("domain asc").Find(&items).Error
	return items, err
}

func uniqueZoneDomainIDs(domainIDs []uint) []uint {
	seen := make(map[uint]struct{}, len(domainIDs))
	ids := make([]uint, 0, len(domainIDs))
	for _, id := range domainIDs {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}
