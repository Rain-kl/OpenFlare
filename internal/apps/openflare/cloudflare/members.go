// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cloudflare

import (
	"context"
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	"github.com/Rain-kl/OpenFlare/internal/listener"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

// QueueGroupSync validates group existence and enqueues full group reconciliation.
func QueueGroupSync(ctx context.Context, groupID uint) (string, error) {
	if _, err := pointing.GetCFPointingGroup(ctx, groupID); err != nil {
		return "", err
	}
	taskID, err := DispatchGroupSync(ctx, groupID, "cloudflare_manual_group_sync")
	if err != nil {
		return "", &dispatchError{err: err}
	}
	return taskID, nil
}

// QueueMemberSync validates member ownership and enqueues reconciliation for one member.
func QueueMemberSync(ctx context.Context, groupID, memberID uint) (string, error) {
	if _, err := pointing.GetCFPointingMember(ctx, groupID, memberID); err != nil {
		return "", err
	}
	taskID, err := DispatchMemberSync(ctx, memberID, "cloudflare_manual_member_sync")
	if err != nil {
		return "", &dispatchError{err: err}
	}
	return taskID, nil
}

// CreateMember adds a ZoneDomain and queues its first synchronization.
func CreateMember(ctx context.Context, groupID uint, input MemberCreateInput) (*MemberItem, error) {
	group, err := pointing.GetCFPointingGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}
	domain, err := site.GetZoneDomainByID(ctx, input.ZoneDomainID)
	if err != nil {
		return nil, err
	}
	memberIDs, err := pointing.DomainBindingIDs(ctx, []uint{domain.ID})
	if err != nil {
		return nil, err
	}
	if memberIDs[domain.ID] != 0 {
		return nil, &conflictError{msg: errMemberExists}
	}
	if err := checkGroupAliases(ctx, group, domain.ID); err != nil {
		return nil, err
	}
	proxied := group.DefaultProxied
	if input.Proxied != nil {
		proxied = *input.Proxied
	}
	if group.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		proxied = false
	}
	member := &pointing.CFPointingMember{GroupID: groupID, ZoneDomainID: domain.ID, Proxied: proxied, SyncStatus: pointing.CFMemberSyncPending}
	if err = pointing.CreateCFPointingMember(ctx, member); err != nil {
		return nil, err
	}
	if group.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: "cloudflare_member_create"})
	}
	if group.Enabled {
		if _, err = DispatchMemberSync(ctx, member.ID, "cloudflare_member_create"); err != nil {
			return nil, &dispatchError{err: err}
		}
	}
	return memberItem(member, domain), nil
}

// UpdateMember updates orange-cloud state and queues reconciliation.
func UpdateMember(ctx context.Context, groupID, memberID uint, input MemberUpdateInput) (*MemberItem, error) {
	group, err := pointing.GetCFPointingGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if group.TargetMode == pointing.CFPointingTargetModeSmartDNS && input.Proxied {
		return nil, newValidationError(errSmartDNSProxyUnsupported)
	}
	member, err := pointing.GetCFPointingMember(ctx, groupID, memberID)
	if err != nil {
		return nil, err
	}
	member.Proxied = input.Proxied
	if group.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		member.Proxied = false
	}
	member.SyncStatus = pointing.CFMemberSyncPending
	member.LastError = ""
	if err = pointing.SaveCFPointingMember(ctx, member); err != nil {
		return nil, err
	}
	if group.Enabled {
		if _, err = DispatchMemberSync(ctx, member.ID, "cloudflare_member_update"); err != nil {
			return nil, &dispatchError{err: err}
		}
	}
	domain, err := site.GetZoneDomainByID(ctx, member.ZoneDomainID)
	if err != nil {
		return nil, err
	}
	return memberItem(member, domain), nil
}

// RemoveMember deletes the managed remote DNS record before removing local state.
func RemoveMember(ctx context.Context, groupID, memberID uint) error {
	member, err := pointing.GetCFPointingMember(ctx, groupID, memberID)
	if err != nil {
		return err
	}
	if err = DeleteManagedRecord(ctx, member.ID); err != nil {
		logger.ErrorF(ctx, "[Cloudflare] delete managed DNS record failed: group_id=%d member_id=%d error=%v", groupID, memberID, err)
		return newValidationError(errDeleteRemoteFailed)
	}
	if err = pointing.DeleteCFPointingMember(ctx, member); err != nil {
		return err
	}
	group, gErr := pointing.GetCFPointingGroup(ctx, groupID)
	if gErr != nil && !errors.Is(gErr, gorm.ErrRecordNotFound) {
		logger.WarnF(ctx, "[Cloudflare] load group after member removal failed: group_id=%d error=%v", groupID, gErr)
		return nil
	}
	if group != nil && group.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: "cloudflare_member_remove"})
	}
	return nil
}

// MoveMember transfers a member from sourceGroupID to targetGroupID.
func MoveMember(ctx context.Context, sourceGroupID, memberID, targetGroupID uint) (*MemberItem, error) {
	if targetGroupID == 0 || targetGroupID == sourceGroupID {
		return nil, newValidationError(errTargetGroupSame)
	}
	sourceGroup, err := pointing.GetCFPointingGroup(ctx, sourceGroupID)
	if err != nil {
		return nil, err
	}
	targetGroup, err := pointing.GetCFPointingGroup(ctx, targetGroupID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newValidationError(errTargetGroupInvalid)
		}
		return nil, err
	}
	member, err := pointing.GetCFPointingMember(ctx, sourceGroupID, memberID)
	if err != nil {
		return nil, err
	}
	if err := checkGroupAliases(ctx, targetGroup, member.ZoneDomainID); err != nil {
		return nil, err
	}
	member.GroupID = targetGroupID
	if targetGroup.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		member.Proxied = false
	}
	member.SyncStatus = pointing.CFMemberSyncPending
	member.LastError = ""
	if err = pointing.SaveCFPointingMember(ctx, member); err != nil {
		return nil, err
	}
	if sourceGroup.TargetMode == pointing.CFPointingTargetModeSmartDNS || targetGroup.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: "cloudflare_member_move"})
	}
	if targetGroup.Enabled {
		if _, err = DispatchMemberSync(ctx, member.ID, "cloudflare_member_move"); err != nil {
			logger.WarnF(ctx, "[Cloudflare] dispatch move sync failed: member_id=%d error=%v", member.ID, err)
		}
	}
	domain, err := site.GetZoneDomainByID(ctx, member.ZoneDomainID)
	if err != nil {
		return nil, err
	}
	return memberItem(member, domain), nil
}

// BatchMoveMembers transfers multiple members from sourceGroupID to targetGroupID.
func BatchMoveMembers(ctx context.Context, sourceGroupID uint, input MemberBatchMoveInput) error {
	if len(input.MemberIDs) == 0 {
		return newValidationError(errNoMembersSelected)
	}
	if input.TargetGroupID == 0 || input.TargetGroupID == sourceGroupID {
		return newValidationError(errTargetGroupSame)
	}
	sourceGroup, err := pointing.GetCFPointingGroup(ctx, sourceGroupID)
	if err != nil {
		return err
	}
	targetGroup, err := pointing.GetCFPointingGroup(ctx, input.TargetGroupID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return newValidationError(errTargetGroupInvalid)
		}
		return err
	}
	var batchErrs []error
	var moving []*pointing.CFPointingMember
	var domainIDs []uint
	for _, memberID := range uniqueIDs(input.MemberIDs) {
		member, getErr := pointing.GetCFPointingMember(ctx, sourceGroupID, memberID)
		if getErr != nil {
			if !errors.Is(getErr, gorm.ErrRecordNotFound) {
				batchErrs = append(batchErrs, getErr)
			}
			continue
		}
		moving = append(moving, member)
		domainIDs = append(domainIDs, member.ZoneDomainID)
	}
	if err := checkGroupAliases(ctx, targetGroup, domainIDs...); err != nil {
		return err
	}
	for _, member := range moving {
		memberID := member.ID
		member.GroupID = input.TargetGroupID
		if targetGroup.TargetMode == pointing.CFPointingTargetModeSmartDNS {
			member.Proxied = false
		}
		member.SyncStatus = pointing.CFMemberSyncPending
		member.LastError = ""
		if saveErr := pointing.SaveCFPointingMember(ctx, member); saveErr != nil {
			logger.ErrorF(ctx, "[Cloudflare] batch move save member failed: member_id=%d error=%v", memberID, saveErr)
			batchErrs = append(batchErrs, saveErr)
			continue
		}
		if targetGroup.Enabled {
			if _, syncErr := DispatchMemberSync(ctx, member.ID, "cloudflare_member_move"); syncErr != nil {
				logger.WarnF(ctx, "[Cloudflare] dispatch batch move sync failed: member_id=%d error=%v", member.ID, syncErr)
			}
		}
	}
	if sourceGroup.TargetMode == pointing.CFPointingTargetModeSmartDNS || targetGroup.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: "cloudflare_member_batch_move"})
	}
	return errors.Join(batchErrs...)
}

// BatchRemoveMembers deletes multiple members and their remote DNS records.
func BatchRemoveMembers(ctx context.Context, sourceGroupID uint, input MemberBatchRemoveInput) error {
	if len(input.MemberIDs) == 0 {
		return newValidationError(errNoMembersSelected)
	}
	sourceGroup, err := pointing.GetCFPointingGroup(ctx, sourceGroupID)
	if err != nil {
		return err
	}
	var batchErrs []error
	for _, memberID := range uniqueIDs(input.MemberIDs) {
		member, getErr := pointing.GetCFPointingMember(ctx, sourceGroupID, memberID)
		if getErr != nil {
			if !errors.Is(getErr, gorm.ErrRecordNotFound) {
				batchErrs = append(batchErrs, getErr)
			}
			continue
		}
		if delErr := DeleteManagedRecord(ctx, member.ID); delErr != nil {
			logger.WarnF(ctx, "[Cloudflare] delete remote record failed during batch remove: member_id=%d error=%v", member.ID, delErr)
		}
		if delErr := pointing.DeleteCFPointingMember(ctx, member); delErr != nil {
			logger.ErrorF(ctx, "[Cloudflare] delete member failed during batch remove: member_id=%d error=%v", member.ID, delErr)
			batchErrs = append(batchErrs, delErr)
		}
	}
	if sourceGroup.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: "cloudflare_member_batch_remove"})
	}
	return errors.Join(batchErrs...)
}

// BatchEnableProxy enables orange-cloud proxy for selected members.
func BatchEnableProxy(ctx context.Context, groupID uint, input MemberBatchProxyInput) error {
	if len(input.MemberIDs) == 0 {
		return newValidationError(errNoMembersSelected)
	}
	group, err := pointing.GetCFPointingGroup(ctx, groupID)
	if err != nil {
		return err
	}
	if group.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		return newValidationError(errSmartDNSProxyUnsupported)
	}
	var firstErr error
	for _, memberID := range uniqueIDs(input.MemberIDs) {
		member, getErr := pointing.GetCFPointingMember(ctx, groupID, memberID)
		if getErr != nil {
			if firstErr == nil {
				firstErr = getErr
			}
			continue
		}
		member.Proxied = true
		member.SyncStatus = pointing.CFMemberSyncPending
		member.LastError = ""
		if saveErr := pointing.SaveCFPointingMember(ctx, member); saveErr != nil {
			logger.ErrorF(ctx, "[Cloudflare] batch enable proxy save member failed: member_id=%d error=%v", memberID, saveErr)
			if firstErr == nil {
				firstErr = saveErr
			}
			continue
		}
		if group.Enabled {
			if _, syncErr := DispatchMemberSync(ctx, member.ID, "cloudflare_member_batch_proxy"); syncErr != nil {
				logger.WarnF(ctx, "[Cloudflare] dispatch batch enable proxy sync failed: member_id=%d error=%v", member.ID, syncErr)
				if firstErr == nil {
					firstErr = &dispatchError{err: syncErr}
				}
			}
		}
	}
	return firstErr
}

func uniqueIDs(ids []uint) []uint {
	if len(ids) == 0 {
		return ids
	}
	seen := make(map[uint]struct{}, len(ids))
	result := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			result = append(result, id)
		}
	}
	return result
}

func listMemberItems(ctx context.Context, groupID uint) ([]MemberItem, error) {
	members, err := pointing.ListCFPointingMembersByGroupID(ctx, groupID)
	if err != nil {
		return nil, err
	}
	items := make([]MemberItem, 0, len(members))
	for i := range members {
		domain, domainErr := site.GetZoneDomainByID(ctx, members[i].ZoneDomainID)
		if domainErr != nil {
			if errors.Is(domainErr, gorm.ErrRecordNotFound) {
				logger.WarnF(ctx, "[Cloudflare] cleaning up orphaned pointing member: member_id=%d zone_domain_id=%d", members[i].ID, members[i].ZoneDomainID)
				if delErr := pointing.DeleteCFPointingMember(ctx, &members[i]); delErr != nil {
					logger.ErrorF(ctx, "[Cloudflare] delete orphaned member failed: member_id=%d error=%v", members[i].ID, delErr)
				}
				continue
			}
			return nil, domainErr
		}
		items = append(items, *memberItem(&members[i], domain))
	}
	return items, nil
}

func memberItem(member *pointing.CFPointingMember, domain *site.ZoneDomain) *MemberItem {
	return &MemberItem{ID: member.ID, GroupID: member.GroupID, ZoneDomainID: member.ZoneDomainID, Domain: domain.Domain, ZoneID: domain.ZoneID, Proxied: member.Proxied, DesiredIP: member.DesiredIP, SyncStatus: member.SyncStatus, LastError: member.LastError, SyncedAt: member.SyncedAt}
}
