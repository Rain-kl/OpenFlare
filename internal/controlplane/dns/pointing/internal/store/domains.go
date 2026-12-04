// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// ListMemberDomainIDs lists the managed site domain IDs, optionally scoped to a group.
func ListMemberDomainIDs(ctx context.Context, groupID *uint) ([]uint, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	query := conn.Model(&model.CFPointingMember{})
	if groupID != nil {
		query = query.Where("group_id = ?", *groupID)
	}
	var ids []uint
	err = query.Pluck("zone_domain_id", &ids).Error
	return ids, err
}

// DomainBindingIDs returns the pointing member IDs for the requested domains.
func DomainBindingIDs(ctx context.Context, domainIDs []uint) (map[uint]uint, error) {
	if len(domainIDs) == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []struct{ ID, ZoneDomainID uint }
	if err := conn.Model(&model.CFPointingMember{}).Select("id", "zone_domain_id").
		Where("zone_domain_id IN ?", domainIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[uint]uint, len(rows))
	for _, row := range rows {
		out[row.ZoneDomainID] = row.ID
	}
	return out, nil
}

// DeleteDomainBinding deletes local state for a domain removed by the site module.
func DeleteDomainBinding(ctx context.Context, domainID uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Where("zone_domain_id = ?", domainID).Delete(&model.CFPointingMember{}).Error
}

// SmartDNSBindingRow contains a group and optionally one of its member domains.
type SmartDNSBindingRow struct {
	GroupID      uint
	PolicyID     uint
	TargetHost   string
	ZoneDomainID *uint
}

// ListSmartDNSBindingRows returns enabled SmartDNS groups and their members in publication order.
func ListSmartDNSBindingRows(ctx context.Context) ([]SmartDNSBindingRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []SmartDNSBindingRow
	err := conn.Table("of_cf_pointing_groups AS g").
		Select("g.id AS group_id, g.smartdns_policy_id AS policy_id, g.smartdns_target_host AS target_host, m.zone_domain_id").
		Joins("LEFT JOIN of_cf_pointing_members AS m ON m.group_id = g.id").
		Where("g.enabled = ? AND g.target_mode = ? AND g.smartdns_policy_id IS NOT NULL", true, model.CFPointingTargetModeSmartDNS).
		Order("g.id DESC, m.id ASC").Scan(&rows).Error
	return rows, err
}

// SmartDNSPolicyInUse checks all referencing groups, including disabled ones.
func SmartDNSPolicyInUse(ctx context.Context, policyID uint) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	var count int64
	err := conn.Model(&model.CFPointingGroup{}).
		Where("target_mode = ? AND smartdns_policy_id = ?", model.CFPointingTargetModeSmartDNS, policyID).
		Count(&count).Error
	return count > 0, err
}
