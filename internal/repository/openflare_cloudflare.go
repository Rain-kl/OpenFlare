// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

const singletonCFConnectionID uint = 1

func cfDB(ctx context.Context) (*gorm.DB, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	return conn, nil
}

// CFPointingMemberContext contains all local state needed to reconcile one member.
type CFPointingMemberContext struct {
	Member model.CFPointingMember
	Group  model.CFPointingGroup
	Domain model.ZoneDomain
	Zone   model.Zone
	Node   model.OpenFlareNode
}

// GetCFConnection returns the global Cloudflare connection.
func GetCFConnection(ctx context.Context) (*model.CFConnection, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var item model.CFConnection
	if err := conn.First(&item, singletonCFConnectionID).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// UpsertCFConnection creates or replaces the global Cloudflare connection.
func UpsertCFConnection(ctx context.Context, item *model.CFConnection) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	item.ID = singletonCFConnectionID
	return conn.Save(item).Error
}

// DeleteCFConnection clears the global Cloudflare connection.
func DeleteCFConnection(ctx context.Context) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Delete(&model.CFConnection{}, singletonCFConnectionID).Error
}

// ListCFPointingGroups lists Cloudflare pointing groups newest first.
func ListCFPointingGroups(ctx context.Context) ([]model.CFPointingGroup, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var items []model.CFPointingGroup
	if err := conn.Order("id desc").Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// UpdateCFPointingGroupTarget updates the active node or custom-record target.
func UpdateCFPointingGroupTarget(ctx context.Context, groupID uint, changes map[string]any) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Model(&model.CFPointingGroup{}).Where("id = ?", groupID).Updates(changes).Error
}

// GetCFPointingGroup returns a group by ID.
func GetCFPointingGroup(ctx context.Context, id uint) (*model.CFPointingGroup, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var item model.CFPointingGroup
	if err := conn.First(&item, id).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// CreateCFPointingGroup creates a group.
func CreateCFPointingGroup(ctx context.Context, item *model.CFPointingGroup) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Create(item).Error
}

// SaveCFPointingGroup persists a group.
func SaveCFPointingGroup(ctx context.Context, item *model.CFPointingGroup) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Save(item).Error
}

// DeleteCFPointingGroup deletes an empty group.
func DeleteCFPointingGroup(ctx context.Context, id uint) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Delete(&model.CFPointingGroup{}, id).Error
}

// CountCFPointingMembersByGroupID counts members in a group.
func CountCFPointingMembersByGroupID(ctx context.Context, groupID uint) (int64, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return 0, err
	}
	var count int64
	err = conn.Table("of_cf_pointing_members AS members").
		Joins("JOIN of_zone_domains AS domains ON domains.id = members.zone_domain_id").
		Where("members.group_id = ?", groupID).Count(&count).Error
	return count, err
}

// ListCFPointingMembersByGroupID lists members by group.
func ListCFPointingMembersByGroupID(ctx context.Context, groupID uint) ([]model.CFPointingMember, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var items []model.CFPointingMember
	if err := conn.Where("group_id = ?", groupID).Order("id asc").Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// ListCFPointingMembersByGroupIDs lists members across several groups in one query.
func ListCFPointingMembersByGroupIDs(ctx context.Context, groupIDs []uint) ([]model.CFPointingMember, error) {
	if len(groupIDs) == 0 {
		return []model.CFPointingMember{}, nil
	}
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var items []model.CFPointingMember
	if err := conn.Where("group_id IN ?", groupIDs).Order("group_id asc, id asc").Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// ListCFPointingMembersByActiveNodeID lists members whose group currently targets a node.
func ListCFPointingMembersByActiveNodeID(ctx context.Context, nodeID uint) ([]model.CFPointingMember, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var items []model.CFPointingMember
	err = conn.Table("of_cf_pointing_members AS members").
		Select("members.*").
		Joins("JOIN of_cf_pointing_groups AS groups ON groups.id = members.group_id").
		Where("groups.active_node_id = ? AND groups.enabled = ?", nodeID, true).
		Order("members.id asc").Scan(&items).Error
	return items, err
}

// GetCFPointingMember returns a member scoped to its group.
func GetCFPointingMember(ctx context.Context, groupID, memberID uint) (*model.CFPointingMember, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var item model.CFPointingMember
	if err := conn.Where("id = ? AND group_id = ?", memberID, groupID).First(&item).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// GetCFPointingMemberByID returns a member by ID.
func GetCFPointingMemberByID(ctx context.Context, id uint) (*model.CFPointingMember, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var item model.CFPointingMember
	if err := conn.First(&item, id).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// GetCFPointingMemberByZoneDomainID returns the member managing a ZoneDomain.
func GetCFPointingMemberByZoneDomainID(ctx context.Context, zoneDomainID uint) (*model.CFPointingMember, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var item model.CFPointingMember
	if err := conn.Where("zone_domain_id = ?", zoneDomainID).First(&item).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// ListCFPointingMembersByZoneDomainIDs returns pointing members for the requested ZoneDomain IDs.
func ListCFPointingMembersByZoneDomainIDs(ctx context.Context, zoneDomainIDs []uint) ([]model.CFPointingMember, error) {
	if len(zoneDomainIDs) == 0 {
		return []model.CFPointingMember{}, nil
	}
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var items []model.CFPointingMember
	if err := conn.Where("zone_domain_id IN ?", zoneDomainIDs).Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// CreateCFPointingMember creates a member.
func CreateCFPointingMember(ctx context.Context, item *model.CFPointingMember) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Create(item).Error
}

// SaveCFPointingMember persists a member.
func SaveCFPointingMember(ctx context.Context, item *model.CFPointingMember) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Save(item).Error
}

// UpdateCFPointingMemberColumns updates selected member fields.
func UpdateCFPointingMemberColumns(ctx context.Context, id uint, changes map[string]any) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Model(&model.CFPointingMember{}).Where("id = ?", id).Updates(changes).Error
}

// DeleteCFPointingMember deletes a member.
func DeleteCFPointingMember(ctx context.Context, item *model.CFPointingMember) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Delete(item).Error
}

// ListAvailableCFZoneDomains returns ZoneDomains not already managed by Cloudflare pointing.
func ListAvailableCFZoneDomains(ctx context.Context) ([]model.ZoneDomain, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var items []model.ZoneDomain
	err = conn.Where(`NOT EXISTS (
		SELECT 1 FROM of_cf_pointing_members AS members
		WHERE members.zone_domain_id = of_zone_domains.id
	)`).Order("domain asc").Find(&items).Error
	return items, err
}

// GetCFPointingMemberContext loads one member and all referenced local objects.
func GetCFPointingMemberContext(ctx context.Context, memberID uint) (*CFPointingMemberContext, error) {
	if _, err := cfDB(ctx); err != nil {
		return nil, err
	}
	member, err := GetCFPointingMemberByID(ctx, memberID)
	if err != nil {
		return nil, err
	}
	group, err := GetCFPointingGroup(ctx, member.GroupID)
	if err != nil {
		return nil, err
	}
	domain, err := GetZoneDomainByID(ctx, member.ZoneDomainID)
	if err != nil {
		return nil, err
	}
	zone, err := GetZoneByID(ctx, domain.ZoneID)
	if err != nil {
		return nil, err
	}
	node := &model.OpenFlareNode{}
	if group.TargetMode == "" || group.TargetMode == model.CFPointingTargetModeNode {
		node, err = GetOpenFlareNodeByID(ctx, group.ActiveNodeID)
		if err != nil {
			return nil, err
		}
	}
	return &CFPointingMemberContext{Member: *member, Group: *group, Domain: *domain, Zone: *zone, Node: *node}, nil
}

// GetZoneDomainByID returns a ZoneDomain by primary key.
func GetZoneDomainByID(ctx context.Context, id uint) (*model.ZoneDomain, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var item model.ZoneDomain
	if err := conn.First(&item, id).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// MarkCFPointingGroupMembersPending resets every member after target changes.
func MarkCFPointingGroupMembersPending(ctx context.Context, groupID uint) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Model(&model.CFPointingMember{}).Where("group_id = ?", groupID).
		Updates(map[string]any{"sync_status": model.CFMemberSyncPending, "last_error": ""}).Error
}

// UpdateCFPointingGroupMembersProxied updates proxied state for every member in a group.
func UpdateCFPointingGroupMembersProxied(ctx context.Context, groupID uint, proxied bool) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Model(&model.CFPointingMember{}).Where("group_id = ?", groupID).
		Update("proxied", proxied).Error
}

// HasPendingCFPointingGroupMembers reports whether a group has members awaiting reconciliation.
func HasPendingCFPointingGroupMembers(ctx context.Context, groupID uint) (bool, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return false, err
	}
	var count int64
	err = conn.Model(&model.CFPointingMember{}).
		Where("group_id = ? AND sync_status = ?", groupID, model.CFMemberSyncPending).
		Count(&count).Error
	return count > 0, err
}

// DeleteCFPointingGroupAndMembers removes a group after its remote records are deleted.
func DeleteCFPointingGroupAndMembers(ctx context.Context, groupID uint) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("group_id = ?", groupID).Delete(&model.CFPointingMember{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.CFPointingGroup{}, groupID).Error
	})
}
