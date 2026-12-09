// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
)

// CFGroupItem aliases cloudflare.GroupItem for Swagger documentation resolution.
type CFGroupItem = cloudflare.GroupItem

// CFGroupDetail aliases cloudflare.GroupDetail for Swagger documentation resolution.
type CFGroupDetail = cloudflare.GroupDetail

// CFGroupList wraps Cloudflare pointing groups and optional selected group detail.
type CFGroupList struct {
	Results []CFGroupItem  `json:"results"`
	Detail  *CFGroupDetail `json:"detail,omitempty"`
}

// CFSyncReceipt confirms a queued Cloudflare reconciliation task.
type CFSyncReceipt struct {
	TaskID string `json:"task_id"`
	State  string `json:"state"`
}

// CFSyncBody specifies optional member scoping when queuing a Cloudflare sync.
type CFSyncBody struct {
	// Optional decimal member record ID; omit to synchronize all members in the group.
	MemberID string `json:"member_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
}

func registerCloudflareBindings(handlers map[string]operationFunc) {
	handlers["openflare_cf_group_list"] = listCFGroups
	handlers["openflare_cf_sync"] = syncCFPointing
}

// @ID openflare_cf_group_list
// @Summary List Cloudflare pointing groups or inspect one group
// @Description Return all configured Cloudflare DNS pointing groups and sync counters, or pass group_id to read full configuration and member domains for one group.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param group_id query string false "Optional decimal pointing group ID for full detail and members"
// @Success 200 {object} OperationResponse{data=CFGroupList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"transports":["mcp"],"scope":"dns:read","effect":"read","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups [get]
func listCFGroups(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	groupPtr, err := optionalRecordID(input, paramGroupID)
	if err != nil {
		return nil, invalidArguments(err)
	}
	if groupPtr != nil {
		detail, err := cloudflare.GetGroup(ctx, *groupPtr)
		if err != nil {
			return nil, resourceFailure(ctx, "get cloudflare group", err)
		}
		return CFGroupList{Results: []CFGroupItem{detail.Group}, Detail: detail}, nil
	}
	items, err := cloudflare.ListGroups(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list cloudflare groups", err)
	}
	return CFGroupList{Results: items}, nil
}

// @ID openflare_cf_sync
// @Summary Sync a Cloudflare pointing group or single member domain
// @Description Queue asynchronous Cloudflare DNS reconciliation for all members in a group, or pass member_id in the body to reconcile a single member.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Param body body CFSyncBody true "Optional member_id scope"
// @Success 200 {object} OperationResponse{data=CFSyncReceipt}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"transports":["mcp"],"scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id}/sync [post]
func syncCFPointing(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	groupID, err := recordID(input, paramGroupID)
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body CFSyncBody
	if err := decodeBodyFields("openflare_cf_sync", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	if body.MemberID != "" {
		memberID, err := parseBodyID(body.MemberID, "member_id")
		if err != nil {
			return nil, invalidArguments(err)
		}
		taskID, err := cloudflare.QueueMemberSync(ctx, groupID, memberID)
		if err != nil {
			return nil, resourceFailure(ctx, "sync cloudflare member", err)
		}
		return CFSyncReceipt{TaskID: taskID, State: stateQueued}, nil
	}
	taskID, err := cloudflare.QueueGroupSync(ctx, groupID)
	if err != nil {
		return nil, resourceFailure(ctx, "sync cloudflare group", err)
	}
	return CFSyncReceipt{TaskID: taskID, State: stateQueued}, nil
}
