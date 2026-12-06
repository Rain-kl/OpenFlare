// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// DeleteUnlinkedDomain removes the domain only while it remains unbound and in the requested zone.
func DeleteUnlinkedDomain(ctx context.Context, zoneID, domainID uint) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	result := conn.Where("id = ? AND zone_id = ? AND proxy_route_id IS NULL", domainID, zoneID).Delete(&zoneDomainRow{})
	return result.RowsAffected > 0, result.Error
}

// DomainNames returns only the domain identities that still exist.
func DomainNames(ctx context.Context, domainIDs []uint) (map[uint]string, error) {
	if len(domainIDs) == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []struct {
		ID     uint
		Domain string
	}
	if err := conn.Model(&zoneDomainRow{}).Select("id", "domain").Where("id IN ?", domainIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	domains := make(map[uint]string, len(rows))
	for _, row := range rows {
		domains[row.ID] = row.Domain
	}
	return domains, nil
}
