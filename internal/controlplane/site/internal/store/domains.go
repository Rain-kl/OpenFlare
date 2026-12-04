// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// DeleteUnlinkedDomain removes the domain only while it remains unbound and in the requested zone.
func DeleteUnlinkedDomain(ctx context.Context, zoneID, domainID uint) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	result := conn.Where("id = ? AND zone_id = ? AND proxy_route_id IS NULL", domainID, zoneID).Delete(&model.ZoneDomain{})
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
	if err := conn.Model(&model.ZoneDomain{}).Select("id", "domain").Where("id IN ?", domainIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	domains := make(map[uint]string, len(rows))
	for _, row := range rows {
		domains[row.ID] = row.Domain
	}
	return domains, nil
}
