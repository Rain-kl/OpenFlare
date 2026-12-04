// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package cloudflare

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/model"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

// CheckNodeFailover switches enabled node groups to healthy backup nodes and fails back after primary recovery.
func CheckNodeFailover(ctx context.Context) (int, error) {
	groups, err := pointing.ListCFPointingGroups(ctx)
	if err != nil {
		return 0, err
	}
	now := time.Now()
	changed := 0
	var dispatchErrors []error
	for i := range groups {
		group := &groups[i]
		if !group.Enabled || (group.TargetMode != "" && group.TargetMode != pointing.CFPointingTargetModeNode) || group.BackupNodeID == nil {
			continue
		}
		didChange, dispatchErr, stepErr := reconcileGroupFailover(ctx, group, now)
		if stepErr != nil {
			return changed, stepErr
		}
		if didChange {
			changed++
		}
		if dispatchErr != nil {
			dispatchErrors = append(dispatchErrors, dispatchErr)
		}
	}
	return changed, errors.Join(dispatchErrors...)
}

func reconcileGroupFailover(ctx context.Context, group *pointing.CFPointingGroup, now time.Time) (changed bool, dispatchErr, err error) {
	targetNodeID, err := resolveFailoverTargetNode(ctx, group, now)
	if err != nil {
		return false, nil, err
	}
	if targetNodeID != group.ActiveNodeID {
		if err = pointing.UpdateCFPointingGroupTarget(ctx, group.ID, map[string]any{"active_node_id": targetNodeID}); err != nil {
			return false, nil, err
		}
		if err = pointing.MarkCFPointingGroupMembersPending(ctx, group.ID); err != nil {
			return false, nil, err
		}
		changed = true
	}
	pending, err := pointing.HasPendingCFPointingGroupMembers(ctx, group.ID)
	if err != nil {
		return changed, nil, err
	}
	if pending {
		if _, syncErr := DispatchGroupSync(ctx, group.ID, "cloudflare_node_failover"); syncErr != nil {
			logger.WarnF(ctx, "[Cloudflare] dispatch failover sync failed: group_id=%d error=%v", group.ID, syncErr)
			dispatchErr = syncErr
		}
	}
	return changed, dispatchErr, nil
}

func resolveFailoverTargetNode(ctx context.Context, group *pointing.CFPointingGroup, now time.Time) (uint, error) {
	primary, primaryErr := cpnode.GetNodeByID(ctx, group.PrimaryNodeID)
	if primaryErr != nil && !errors.Is(primaryErr, gorm.ErrRecordNotFound) {
		return 0, primaryErr
	}
	if primaryErr == nil && isNodeHealthyForFailover(primary, now) {
		return group.PrimaryNodeID, nil
	}
	backup, backupErr := cpnode.GetNodeByID(ctx, *group.BackupNodeID)
	if backupErr != nil && !errors.Is(backupErr, gorm.ErrRecordNotFound) {
		return 0, backupErr
	}
	if backupErr == nil && isNodeHealthyForFailover(backup, now) {
		return *group.BackupNodeID, nil
	}
	return group.ActiveNodeID, nil
}

func isNodeHealthyForFailover(node *model.OpenFlareNode, now time.Time) bool {
	if node == nil || node.IsQuarantined() || node.Status == "offline" || node.OpenrestyStatus == "unhealthy" || strings.TrimSpace(node.LastError) != "" {
		return false
	}
	return node.LastSeenAt != nil && now.Sub(*node.LastSeenAt) <= 60*time.Second
}

// FailoverQuarantinedNode switches enabled pointing groups away from a quarantined node
// to a healthy peer node when available, reporting groups with no healthy standby.
func FailoverQuarantinedNode(ctx context.Context, nodeID uint) ([]string, []string, error) {
	groups, err := pointing.ListCFPointingGroups(ctx)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	switched := make([]string, 0)
	unbacked := make([]string, 0)
	var dispatchErrors []error

	for i := range groups {
		group := &groups[i]
		if !group.Enabled || (group.TargetMode != "" && group.TargetMode != pointing.CFPointingTargetModeNode) || group.ActiveNodeID != nodeID {
			continue
		}
		var fallbackID *uint
		switch {
		case group.ActiveNodeID == group.PrimaryNodeID && group.BackupNodeID != nil:
			fallbackID = group.BackupNodeID
		case group.BackupNodeID != nil && group.ActiveNodeID == *group.BackupNodeID:
			fallbackID = &group.PrimaryNodeID
		}
		if fallbackID == nil || *fallbackID == nodeID {
			unbacked = append(unbacked, group.Name)
			continue
		}
		fallback, fallbackErr := cpnode.GetNodeByID(ctx, *fallbackID)
		if fallbackErr != nil && !errors.Is(fallbackErr, gorm.ErrRecordNotFound) {
			return switched, unbacked, fallbackErr
		}
		if fallbackErr != nil || !isNodeHealthyForFailover(fallback, now) {
			unbacked = append(unbacked, group.Name)
			continue
		}
		if err = pointing.UpdateCFPointingGroupTarget(ctx, group.ID, map[string]any{"active_node_id": *fallbackID}); err != nil {
			return switched, unbacked, err
		}
		if err = pointing.MarkCFPointingGroupMembersPending(ctx, group.ID); err != nil {
			return switched, unbacked, err
		}
		if _, err = DispatchGroupSync(ctx, group.ID, "cloudflare_node_quarantine"); err != nil {
			logger.WarnF(ctx, "[Cloudflare] dispatch quarantine failover sync failed: group_id=%d error=%v", group.ID, err)
			dispatchErrors = append(dispatchErrors, err)
			continue
		}
		switched = append(switched, group.Name)
	}
	return switched, unbacked, errors.Join(dispatchErrors...)
}
