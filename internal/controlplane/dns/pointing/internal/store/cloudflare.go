// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

const singletonCFConnectionID uint = 1

func cfDB(ctx context.Context) (*gorm.DB, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	return conn, nil
}

// GetCFConnection returns the global Cloudflare connection.
func GetCFConnection(ctx context.Context) (*CFConnection, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var item cfConnectionRow
	if err := conn.First(&item, singletonCFConnectionID).Error; err != nil {
		return nil, err
	}
	return (*CFConnection)(&item), nil
}

// UpsertCFConnection creates or replaces the global Cloudflare connection.
func UpsertCFConnection(ctx context.Context, item *CFConnection) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	item.ID = singletonCFConnectionID
	return conn.Save((*cfConnectionRow)(item)).Error
}

// DeleteCFConnection clears the global Cloudflare connection.
func DeleteCFConnection(ctx context.Context) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Delete(&cfConnectionRow{}, singletonCFConnectionID).Error
}

// ListCFPointingGroups lists Cloudflare pointing groups newest first.
func ListCFPointingGroups(ctx context.Context) ([]CFPointingGroup, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var rows []cfPointingGroupRow
	if err := conn.Order("id desc").Find(&rows).Error; err != nil {
		return nil, err
	}
	return pointingGroupsFromRows(rows), nil
}

// UpdateCFPointingGroupTarget updates the active node or custom-record target.
func UpdateCFPointingGroupTarget(ctx context.Context, groupID uint, changes map[string]any) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Model(&cfPointingGroupRow{}).Where("id = ?", groupID).Updates(changes).Error
}

// GetCFPointingGroup returns a group by ID.
func GetCFPointingGroup(ctx context.Context, id uint) (*CFPointingGroup, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var item cfPointingGroupRow
	if err := conn.First(&item, id).Error; err != nil {
		return nil, err
	}
	return (*CFPointingGroup)(&item), nil
}

// CreateCFPointingGroup creates a group.
func CreateCFPointingGroup(ctx context.Context, item *CFPointingGroup) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Create((*cfPointingGroupRow)(item)).Error
}

// SaveCFPointingGroup persists a group.
func SaveCFPointingGroup(ctx context.Context, item *CFPointingGroup) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Save((*cfPointingGroupRow)(item)).Error
}

// ListCFPointingMembersByGroupID lists members by group.
func ListCFPointingMembersByGroupID(ctx context.Context, groupID uint) ([]CFPointingMember, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var rows []cfPointingMemberRow
	if err := conn.Where("group_id = ?", groupID).Order("id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	return pointingMembersFromRows(rows), nil
}

// ListCFPointingMembersByActiveNodeID lists members whose group currently targets a node.
func ListCFPointingMembersByActiveNodeID(ctx context.Context, nodeID uint) ([]CFPointingMember, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var rows []cfPointingMemberRow
	err = conn.Table("of_cf_pointing_members AS members").
		Select("members.*").
		Joins("JOIN of_cf_pointing_groups AS groups ON groups.id = members.group_id").
		Where("groups.active_node_id = ? AND groups.enabled = ?", nodeID, true).
		Order("members.id asc").Scan(&rows).Error
	return pointingMembersFromRows(rows), err
}

// GetCFPointingMember returns a member scoped to its group.
func GetCFPointingMember(ctx context.Context, groupID, memberID uint) (*CFPointingMember, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var item cfPointingMemberRow
	if err := conn.Where("id = ? AND group_id = ?", memberID, groupID).First(&item).Error; err != nil {
		return nil, err
	}
	return (*CFPointingMember)(&item), nil
}

// GetCFPointingMemberByID returns a member by ID.
func GetCFPointingMemberByID(ctx context.Context, id uint) (*CFPointingMember, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return nil, err
	}
	var item cfPointingMemberRow
	if err := conn.First(&item, id).Error; err != nil {
		return nil, err
	}
	return (*CFPointingMember)(&item), nil
}

func pointingGroupsFromRows(rows []cfPointingGroupRow) []CFPointingGroup {
	if rows == nil {
		return nil
	}
	items := make([]CFPointingGroup, len(rows))
	for i := range rows {
		items[i] = CFPointingGroup(rows[i])
	}
	return items
}

func pointingMembersFromRows(rows []cfPointingMemberRow) []CFPointingMember {
	if rows == nil {
		return nil
	}
	items := make([]CFPointingMember, len(rows))
	for i := range rows {
		items[i] = CFPointingMember(rows[i])
	}
	return items
}

// CreateCFPointingMember creates a member.
func CreateCFPointingMember(ctx context.Context, item *CFPointingMember) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Create((*cfPointingMemberRow)(item)).Error
}

// SaveCFPointingMember persists a member.
func SaveCFPointingMember(ctx context.Context, item *CFPointingMember) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Save((*cfPointingMemberRow)(item)).Error
}

// UpdateCFPointingMemberColumns updates selected member fields.
func UpdateCFPointingMemberColumns(ctx context.Context, id uint, changes map[string]any) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Model(&cfPointingMemberRow{}).Where("id = ?", id).Updates(changes).Error
}

// DeleteCFPointingMember deletes a member.
func DeleteCFPointingMember(ctx context.Context, item *CFPointingMember) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Delete((*cfPointingMemberRow)(item)).Error
}

// MarkCFPointingGroupMembersPending resets every member after target changes.
func MarkCFPointingGroupMembersPending(ctx context.Context, groupID uint) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Model(&cfPointingMemberRow{}).Where("group_id = ?", groupID).
		Updates(map[string]any{"sync_status": CFMemberSyncPending, "last_error": ""}).Error
}

// UpdateCFPointingGroupMembersProxied updates proxied state for every member in a group.
func UpdateCFPointingGroupMembersProxied(ctx context.Context, groupID uint, proxied bool) error {
	conn, err := cfDB(ctx)
	if err != nil {
		return err
	}
	return conn.Model(&cfPointingMemberRow{}).Where("group_id = ?", groupID).
		Update("proxied", proxied).Error
}

// HasPendingCFPointingGroupMembers reports whether a group has members awaiting reconciliation.
func HasPendingCFPointingGroupMembers(ctx context.Context, groupID uint) (bool, error) {
	conn, err := cfDB(ctx)
	if err != nil {
		return false, err
	}
	var count int64
	err = conn.Model(&cfPointingMemberRow{}).
		Where("group_id = ? AND sync_status = ?", groupID, CFMemberSyncPending).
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
		if err := tx.Where("group_id = ?", groupID).Delete(&cfPointingMemberRow{}).Error; err != nil {
			return err
		}
		return tx.Delete(&cfPointingGroupRow{}, groupID).Error
	})
}
