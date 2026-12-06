// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pointing

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing/internal/store"
)

// Cloudflare pointing source, status, sync, and target mode constants.
const (
	CFConnectionSourceDNSAccount = store.CFConnectionSourceDNSAccount
	CFConnectionSourceStandalone = store.CFConnectionSourceStandalone

	CFConnectionStatusReady = store.CFConnectionStatusReady
	CFConnectionStatusError = store.CFConnectionStatusError

	CFMemberSyncPending = store.CFMemberSyncPending
	CFMemberSyncing     = store.CFMemberSyncing
	CFMemberSyncOK      = store.CFMemberSyncOK
	CFMemberSyncError   = store.CFMemberSyncError

	CFPointingTargetModeNode     = store.CFPointingTargetModeNode
	CFPointingTargetModeCustom   = store.CFPointingTargetModeCustom
	CFPointingTargetModeSmartDNS = store.CFPointingTargetModeSmartDNS
)

// CFConnection describes the global Cloudflare API credential source.
type CFConnection = store.CFConnection

// CFPointingGroup describes a reusable target group for DNS records.
type CFPointingGroup = store.CFPointingGroup

// CFPointingMember describes one managed ZoneDomain DNS record.
type CFPointingMember = store.CFPointingMember

// GetCFConnection returns the global Cloudflare connection.
func GetCFConnection(ctx context.Context) (*CFConnection, error) {
	return store.GetCFConnection(ctx)
}

// UpsertCFConnection creates or replaces the global Cloudflare connection.
func UpsertCFConnection(ctx context.Context, item *CFConnection) error {
	return store.UpsertCFConnection(ctx, item)
}

// DeleteCFConnection clears the global Cloudflare connection.
func DeleteCFConnection(ctx context.Context) error {
	return store.DeleteCFConnection(ctx)
}

// ListCFPointingGroups lists Cloudflare pointing groups newest first.
func ListCFPointingGroups(ctx context.Context) ([]CFPointingGroup, error) {
	return store.ListCFPointingGroups(ctx)
}

// UpdateCFPointingGroupTarget updates the active node or custom-record target.
func UpdateCFPointingGroupTarget(ctx context.Context, groupID uint, changes map[string]any) error {
	return store.UpdateCFPointingGroupTarget(ctx, groupID, changes)
}

// GetCFPointingGroup returns a group by ID.
func GetCFPointingGroup(ctx context.Context, id uint) (*CFPointingGroup, error) {
	return store.GetCFPointingGroup(ctx, id)
}

// CreateCFPointingGroup creates a group.
func CreateCFPointingGroup(ctx context.Context, item *CFPointingGroup) error {
	return store.CreateCFPointingGroup(ctx, item)
}

// SaveCFPointingGroup persists a group.
func SaveCFPointingGroup(ctx context.Context, item *CFPointingGroup) error {
	return store.SaveCFPointingGroup(ctx, item)
}

// ListCFPointingMembersByGroupID lists members by group.
func ListCFPointingMembersByGroupID(ctx context.Context, groupID uint) ([]CFPointingMember, error) {
	return store.ListCFPointingMembersByGroupID(ctx, groupID)
}

// ListCFPointingMembersByActiveNodeID lists members whose group currently targets a node.
func ListCFPointingMembersByActiveNodeID(ctx context.Context, nodeID uint) ([]CFPointingMember, error) {
	return store.ListCFPointingMembersByActiveNodeID(ctx, nodeID)
}

// GetCFPointingMember returns a member scoped to its group.
func GetCFPointingMember(ctx context.Context, groupID, memberID uint) (*CFPointingMember, error) {
	return store.GetCFPointingMember(ctx, groupID, memberID)
}

// GetCFPointingMemberByID returns a member by ID.
func GetCFPointingMemberByID(ctx context.Context, id uint) (*CFPointingMember, error) {
	return store.GetCFPointingMemberByID(ctx, id)
}

// CreateCFPointingMember creates a member.
func CreateCFPointingMember(ctx context.Context, item *CFPointingMember) error {
	return store.CreateCFPointingMember(ctx, item)
}

// SaveCFPointingMember persists a member.
func SaveCFPointingMember(ctx context.Context, item *CFPointingMember) error {
	return store.SaveCFPointingMember(ctx, item)
}

// UpdateCFPointingMemberColumns updates selected member fields.
func UpdateCFPointingMemberColumns(ctx context.Context, id uint, changes map[string]any) error {
	return store.UpdateCFPointingMemberColumns(ctx, id, changes)
}

// DeleteCFPointingMember deletes a member.
func DeleteCFPointingMember(ctx context.Context, item *CFPointingMember) error {
	return store.DeleteCFPointingMember(ctx, item)
}

// MarkCFPointingGroupMembersPending resets every member after target changes.
func MarkCFPointingGroupMembersPending(ctx context.Context, groupID uint) error {
	return store.MarkCFPointingGroupMembersPending(ctx, groupID)
}

// UpdateCFPointingGroupMembersProxied updates proxied state for every member in a group.
func UpdateCFPointingGroupMembersProxied(ctx context.Context, groupID uint, proxied bool) error {
	return store.UpdateCFPointingGroupMembersProxied(ctx, groupID, proxied)
}

// HasPendingCFPointingGroupMembers reports whether a group has members awaiting reconciliation.
func HasPendingCFPointingGroupMembers(ctx context.Context, groupID uint) (bool, error) {
	return store.HasPendingCFPointingGroupMembers(ctx, groupID)
}

// DeleteCFPointingGroupAndMembers removes a group after its remote records are deleted.
func DeleteCFPointingGroupAndMembers(ctx context.Context, groupID uint) error {
	return store.DeleteCFPointingGroupAndMembers(ctx, groupID)
}
