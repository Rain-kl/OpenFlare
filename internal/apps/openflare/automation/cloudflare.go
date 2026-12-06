// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
)

// CFConnectionView aliases cloudflare.ConnectionView for Swagger documentation resolution.
type CFConnectionView = cloudflare.ConnectionView

// CFOverview aliases cloudflare.Overview for Swagger documentation resolution.
type CFOverview = cloudflare.Overview

// CFAvailableDomain aliases cloudflare.AvailableDomain for Swagger documentation resolution.
type CFAvailableDomain = cloudflare.AvailableDomain

// CFGroupItem aliases cloudflare.GroupItem for Swagger documentation resolution.
type CFGroupItem = cloudflare.GroupItem

// CFGroupDetail aliases cloudflare.GroupDetail for Swagger documentation resolution.
type CFGroupDetail = cloudflare.GroupDetail

// CFMemberItem aliases cloudflare.MemberItem for Swagger documentation resolution.
type CFMemberItem = cloudflare.MemberItem

// CFAvailableDomainList wraps ZoneDomains eligible for Cloudflare pointing.
type CFAvailableDomainList struct {
	Results []CFAvailableDomain `json:"results"`
}

// CFGroupList wraps Cloudflare pointing groups.
type CFGroupList struct {
	Results []CFGroupItem `json:"results"`
}

// CFSyncReceipt confirms a queued Cloudflare reconciliation task.
type CFSyncReceipt struct {
	TaskID string `json:"task_id"`
	State  string `json:"state"`
}

// CFResourceState confirms deletion or batch changes in Cloudflare pointing.
type CFResourceState struct {
	TargetID string `json:"target_id,omitempty"`
	Count    int    `json:"count,omitempty"`
	State    string `json:"state"`
}

// CFConnectionBody configures Cloudflare DNS pointing credentials (write-only token).
type CFConnectionBody struct {
	// Credential source mode: dns_account or standalone.
	Source string `json:"source" binding:"required" enums:"dns_account,standalone"`
	// Referenced decimal DNS account ID when source is dns_account.
	DNSAccountID string `json:"dns_account_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Write-only Cloudflare API token when source is standalone (never returned on read).
	APIToken string `json:"api_token,omitempty" maxLength:"512"`
}

// CFGroupBody creates or updates a Cloudflare pointing group.
type CFGroupBody struct {
	// Display name for the pointing group.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Routing target mode: edge_node, cname, or smartdns.
	TargetMode string `json:"target_mode" binding:"required" enums:"edge_node,cname,smartdns"`
	// Record type when target_mode is edge_node (for example A, AAAA, CNAME).
	RecordType string `json:"record_type,omitempty" maxLength:"16"`
	// Fixed record value or CNAME target depending on target_mode.
	RecordContent string `json:"record_content,omitempty" maxLength:"255"`
	// Optional SmartDNS policy record ID when target_mode is smartdns.
	SmartDNSPolicyID string `json:"smartdns_policy_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Optional custom SmartDNS CNAME hostname override.
	SmartDNSTargetHost string `json:"smartdns_target_host,omitempty" maxLength:"253"`
	// Primary edge node record ID when target_mode is edge_node.
	PrimaryNodeID string `json:"primary_node_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Optional backup failover edge node record ID.
	BackupNodeID string `json:"backup_node_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Enable Cloudflare orange-cloud proxy by default for new members.
	DefaultProxied bool `json:"default_proxied,omitempty"`
	// Enable automatic DNS synchronization for this group.
	Enabled bool `json:"enabled,omitempty"`
	// DNS TTL in seconds (1 for automatic, or 60-86400).
	TTL *int `json:"ttl,omitempty" minimum:"1" maximum:"86400"`
}

// CFMemberCreateBody adds a ZoneDomain to a Cloudflare pointing group.
type CFMemberCreateBody struct {
	// Decimal ZoneDomain record ID to add to the group.
	ZoneDomainID string `json:"zone_domain_id" binding:"required" pattern:"^[1-9][0-9]{0,18}$"`
	// Optional per-member orange-cloud proxy override.
	Proxied *bool `json:"proxied,omitempty"`
}

// CFMemberUpdateBody toggles Cloudflare orange-cloud proxy on one member.
type CFMemberUpdateBody struct {
	// Whether Cloudflare proxy (orange cloud) is enabled for this hostname.
	Proxied bool `json:"proxied"`
}

// CFMemberMoveBody moves a pointing member into another group.
type CFMemberMoveBody struct {
	// Destination pointing group decimal ID.
	TargetGroupID string `json:"target_group_id" binding:"required" pattern:"^[1-9][0-9]{0,18}$"`
}

// CFMemberBatchMoveBody moves multiple pointing members into another group.
type CFMemberBatchMoveBody struct {
	// Decimal member record IDs to move.
	MemberIDs []string `json:"member_ids" binding:"required" minItems:"1"`
	// Destination pointing group decimal ID.
	TargetGroupID string `json:"target_group_id" binding:"required" pattern:"^[1-9][0-9]{0,18}$"`
}

// CFMemberBatchIDsBody identifies multiple pointing members for batch actions.
type CFMemberBatchIDsBody struct {
	// Decimal member record IDs to act on.
	MemberIDs []string `json:"member_ids" binding:"required" minItems:"1"`
}

func registerCloudflareBindings(handlers map[string]operationFunc) {
	handlers["openflare_cf_connection_get"] = getCFConnection
	handlers["openflare_cf_connection_set"] = setCFConnection
	handlers["openflare_cf_connection_verify"] = verifyCFConnection
	handlers["openflare_cf_connection_clear"] = clearCFConnection
	handlers["openflare_cf_overview"] = getCFOverview
	handlers["openflare_cf_available_domains"] = listCFAvailableDomains
	handlers["openflare_cf_group_list"] = listCFGroups
	handlers["openflare_cf_group_get"] = getCFGroup
	handlers["openflare_cf_group_create"] = createCFGroup
	handlers["openflare_cf_group_update"] = updateCFGroup
	handlers["openflare_cf_group_delete"] = deleteCFGroup
	handlers["openflare_cf_group_sync"] = syncCFGroup
	handlers["openflare_cf_member_add"] = createCFMember
	handlers["openflare_cf_member_update"] = updateCFMember
	handlers["openflare_cf_member_move"] = moveCFMember
	handlers["openflare_cf_member_delete"] = removeCFMember
	handlers["openflare_cf_member_sync"] = syncCFMember
	handlers["openflare_cf_members_batch_move"] = batchMoveCFMembers
	handlers["openflare_cf_members_batch_delete"] = batchRemoveCFMembers
	handlers["openflare_cf_members_batch_proxy"] = batchProxyCFMembers
}

// @ID openflare_cf_connection_get
// @Summary Get Cloudflare pointing connection state
// @Description Return the configured Cloudflare pointing credential mode and verification status without secrets.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=CFConnectionView}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"cf connection-get","scope":"dns:read","effect":"read"}
// @Router /api/v1/automation/cloudflare/connection [get]
func getCFConnection(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	view, err := cloudflare.GetConnection(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "get cloudflare connection", err)
	}
	return view, nil
}

// @ID openflare_cf_connection_set
// @Summary Configure Cloudflare pointing credentials
// @Description Bind a DNS account or save a write-only Cloudflare API token for automated DNS pointing.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body CFConnectionBody true "Credential source configuration"
// @Success 200 {object} OperationResponse{data=CFConnectionView}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"cf connection-set","scope":"dns:write","effect":"write"}
// @Router /api/v1/automation/cloudflare/connection [post]
func setCFConnection(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body CFConnectionBody
	if err := decodeBodyFields("openflare_cf_connection_set", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	dnsAccountPtr, err := optionalRecordID(map[string]string{"dns_account_id": strings.TrimSpace(body.DNSAccountID)}, "dns_account_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var dnsAccountID uint
	if dnsAccountPtr != nil {
		dnsAccountID = *dnsAccountPtr
	}
	view, err := cloudflare.SaveConnection(ctx, cloudflare.ConnectionInput{
		Source:       strings.TrimSpace(body.Source),
		DNSAccountID: dnsAccountID,
		APIToken:     strings.TrimSpace(body.APIToken),
	})
	if err != nil {
		return nil, resourceFailure(ctx, "save cloudflare connection", err)
	}
	return view, nil
}

// @ID openflare_cf_connection_verify
// @Summary Verify Cloudflare pointing credentials
// @Description Validate the saved Cloudflare API token against Cloudflare's token verification API.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=CFConnectionView}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"cf connection-verify","scope":"dns:write","effect":"write"}
// @Router /api/v1/automation/cloudflare/connection/verify [post]
func verifyCFConnection(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	view, err := cloudflare.VerifyConnection(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "verify cloudflare connection", err)
	}
	return view, nil
}

// @ID openflare_cf_connection_clear
// @Summary Clear Cloudflare pointing credentials
// @Description Remove the configured Cloudflare DNS pointing credential.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=CFResourceState}
// @Failure 401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"cf connection-clear","scope":"dns:write","effect":"write"}
// @Router /api/v1/automation/cloudflare/connection [delete]
func clearCFConnection(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	if err := cloudflare.ClearConnection(ctx); err != nil {
		return nil, resourceFailure(ctx, "clear cloudflare connection", err)
	}
	return CFResourceState{State: "cleared"}, nil
}

// @ID openflare_cf_overview
// @Summary Get Cloudflare pointing overview
// @Description Return connection readiness, group totals, and sync health counters across all Cloudflare pointing groups.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=CFOverview}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"cf overview","scope":"dns:read","effect":"read"}
// @Router /api/v1/automation/cloudflare/overview [get]
func getCFOverview(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	overview, err := cloudflare.GetOverview(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "get cloudflare overview", err)
	}
	return overview, nil
}

// @ID openflare_cf_available_domains
// @Summary List domains eligible for Cloudflare pointing
// @Description Return registered ZoneDomains that can be attached to Cloudflare pointing groups.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=CFAvailableDomainList}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"cf domains","scope":"dns:read","effect":"read"}
// @Router /api/v1/automation/cloudflare/domains [get]
func listCFAvailableDomains(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	items, err := cloudflare.ListAvailableDomains(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list cloudflare available domains", err)
	}
	return CFAvailableDomainList{Results: items}, nil
}

// @ID openflare_cf_group_list
// @Summary List Cloudflare pointing groups
// @Description Return all configured Cloudflare DNS pointing groups and their sync counters.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=CFGroupList}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"cf group-list","scope":"dns:read","effect":"read"}
// @Router /api/v1/automation/cloudflare/groups [get]
func listCFGroups(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	items, err := cloudflare.ListGroups(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list cloudflare groups", err)
	}
	return CFGroupList{Results: items}, nil
}

// @ID openflare_cf_group_get
// @Summary Get Cloudflare pointing group detail
// @Description Return full configuration and bound member domains for one Cloudflare pointing group.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Success 200 {object} OperationResponse{data=CFGroupDetail}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"cf group-get","scope":"dns:read","effect":"read","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id} [get]
func getCFGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	detail, err := cloudflare.GetGroup(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get cloudflare group", err)
	}
	return detail, nil
}

func mapCFGroupInput(body CFGroupBody) (cloudflare.GroupInput, error) {
	smartDNSPolicyID, err := optionalRecordID(map[string]string{"smartdns_policy_id": strings.TrimSpace(body.SmartDNSPolicyID)}, "smartdns_policy_id")
	if err != nil {
		return cloudflare.GroupInput{}, err
	}
	primaryPtr, err := optionalRecordID(map[string]string{"primary_node_id": strings.TrimSpace(body.PrimaryNodeID)}, "primary_node_id")
	if err != nil {
		return cloudflare.GroupInput{}, err
	}
	var primaryNodeID uint
	if primaryPtr != nil {
		primaryNodeID = *primaryPtr
	}
	backupNodeID, err := optionalRecordID(map[string]string{"backup_node_id": strings.TrimSpace(body.BackupNodeID)}, "backup_node_id")
	if err != nil {
		return cloudflare.GroupInput{}, err
	}
	return cloudflare.GroupInput{
		Name:               body.Name,
		TargetMode:         body.TargetMode,
		RecordType:         body.RecordType,
		RecordContent:      body.RecordContent,
		SmartDNSPolicyID:   smartDNSPolicyID,
		SmartDNSTargetHost: body.SmartDNSTargetHost,
		PrimaryNodeID:      primaryNodeID,
		BackupNodeID:       backupNodeID,
		DefaultProxied:     body.DefaultProxied,
		Enabled:            body.Enabled,
		TTL:                body.TTL,
	}, nil
}

// @ID openflare_cf_group_create
// @Summary Create a Cloudflare pointing group
// @Description Create a Cloudflare DNS pointing group targeting an edge node, CNAME, or SmartDNS policy.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body CFGroupBody true "Cloudflare pointing group configuration"
// @Success 200 {object} OperationResponse{data=CFGroupItem}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"cf group-create","scope":"dns:write","effect":"write"}
// @Router /api/v1/automation/cloudflare/groups [post]
func createCFGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body CFGroupBody
	if err := decodeBodyFields("openflare_cf_group_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	in, err := mapCFGroupInput(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := cloudflare.CreateGroup(ctx, in)
	if err != nil {
		return nil, resourceFailure(ctx, "create cloudflare group", err)
	}
	return item, nil
}

// @ID openflare_cf_group_update
// @Summary Update a Cloudflare pointing group
// @Description Update a Cloudflare pointing group and enqueue reconciliation when enabled.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Param body body CFGroupBody true "Updated Cloudflare pointing group configuration"
// @Success 200 {object} OperationResponse{data=CFGroupItem}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"cf group-update","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id} [patch]
func updateCFGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body CFGroupBody
	if err := decodeBodyFields("openflare_cf_group_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	in, err := mapCFGroupInput(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := cloudflare.UpdateGroup(ctx, id, in)
	if err != nil {
		return nil, resourceFailure(ctx, "update cloudflare group", err)
	}
	return item, nil
}

// @ID openflare_cf_group_delete
// @Summary Delete a Cloudflare pointing group
// @Description Delete an empty Cloudflare pointing group.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Success 200 {object} OperationResponse{data=CFResourceState}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"cf group-delete","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id} [delete]
func deleteCFGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := cloudflare.DeleteGroup(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete cloudflare group", err)
	}
	return CFResourceState{TargetID: decimalID(id), State: stateDeleted}, nil
}

// @ID openflare_cf_group_sync
// @Summary Sync all domains in a Cloudflare pointing group
// @Description Queue asynchronous Cloudflare DNS reconciliation for all members in a group.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Success 200 {object} OperationResponse{data=CFSyncReceipt}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"cf group-sync","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id}/sync [post]
func syncCFGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	taskID, err := cloudflare.QueueGroupSync(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "sync cloudflare group", err)
	}
	return CFSyncReceipt{TaskID: taskID, State: stateQueued}, nil
}

// @ID openflare_cf_member_add
// @Summary Add a domain to a Cloudflare pointing group
// @Description Attach a registered ZoneDomain to a Cloudflare pointing group and trigger initial sync when enabled.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Param body body CFMemberCreateBody true "Domain attachment parameters"
// @Success 200 {object} OperationResponse{data=CFMemberItem}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"cf member-add","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id}/members [post]
func createCFMember(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	groupID, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body CFMemberCreateBody
	if err := decodeBodyFields("openflare_cf_member_add", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	domainID, err := recordID(map[string]string{"zone_domain_id": body.ZoneDomainID}, "zone_domain_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := cloudflare.CreateMember(ctx, groupID, cloudflare.MemberCreateInput{
		ZoneDomainID: domainID,
		Proxied:      body.Proxied,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "add cloudflare group member", err)
	}
	return item, nil
}

// @ID openflare_cf_member_update
// @Summary Update a Cloudflare pointing member proxy mode
// @Description Update orange-cloud proxy status for a member domain and queue reconciliation.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Param member_id path string true "Decimal member record ID"
// @Param body body CFMemberUpdateBody true "Member proxy update"
// @Success 200 {object} OperationResponse{data=CFMemberItem}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"cf member-update","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"},"member_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id}/members/{member_id} [patch]
func updateCFMember(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	groupID, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	memberID, err := recordID(input, "member_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body CFMemberUpdateBody
	if err := decodeBodyFields("openflare_cf_member_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	item, err := cloudflare.UpdateMember(ctx, groupID, memberID, cloudflare.MemberUpdateInput{Proxied: body.Proxied})
	if err != nil {
		return nil, resourceFailure(ctx, "update cloudflare member", err)
	}
	return item, nil
}

// @ID openflare_cf_member_move
// @Summary Move a Cloudflare pointing member to another group
// @Description Reassign a member domain to another pointing group and queue DNS synchronization.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Source decimal pointing group ID"
// @Param member_id path string true "Decimal member record ID"
// @Param body body CFMemberMoveBody true "Target group destination"
// @Success 200 {object} OperationResponse{data=CFMemberItem}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"cf member-move","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"},"member_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id}/members/{member_id}/move [post]
func moveCFMember(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	groupID, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	memberID, err := recordID(input, "member_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body CFMemberMoveBody
	if err := decodeBodyFields("openflare_cf_member_move", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	targetGroupID, err := recordID(map[string]string{"target_group_id": body.TargetGroupID}, "target_group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := cloudflare.MoveMember(ctx, groupID, memberID, targetGroupID)
	if err != nil {
		return nil, resourceFailure(ctx, "move cloudflare member", err)
	}
	return item, nil
}

// @ID openflare_cf_member_delete
// @Summary Remove a domain from a Cloudflare pointing group
// @Description Remove a member domain from the pointing group and delete its managed DNS record when tracked.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Param member_id path string true "Decimal member record ID"
// @Success 200 {object} OperationResponse{data=CFResourceState}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"cf member-delete","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"},"member_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id}/members/{member_id} [delete]
func removeCFMember(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	groupID, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	memberID, err := recordID(input, "member_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := cloudflare.RemoveMember(ctx, groupID, memberID); err != nil {
		return nil, resourceFailure(ctx, "remove cloudflare member", err)
	}
	return CFResourceState{TargetID: decimalID(memberID), State: stateDeleted}, nil
}

// @ID openflare_cf_member_sync
// @Summary Sync one Cloudflare pointing member
// @Description Queue asynchronous Cloudflare DNS reconciliation for a single member domain.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Param member_id path string true "Decimal member record ID"
// @Success 200 {object} OperationResponse{data=CFSyncReceipt}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"cf member-sync","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"},"member_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id}/members/{member_id}/sync [post]
func syncCFMember(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	groupID, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	memberID, err := recordID(input, "member_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	taskID, err := cloudflare.QueueMemberSync(ctx, groupID, memberID)
	if err != nil {
		return nil, resourceFailure(ctx, "sync cloudflare member", err)
	}
	return CFSyncReceipt{TaskID: taskID, State: stateQueued}, nil
}

// @ID openflare_cf_members_batch_move
// @Summary Batch move Cloudflare pointing members
// @Description Move multiple member domains from source group to target_group_id.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Source decimal pointing group ID"
// @Param body body CFMemberBatchMoveBody true "Member IDs and target group ID"
// @Success 200 {object} OperationResponse{data=CFResourceState}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"cf members-move","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id}/members/batch-move [post]
func batchMoveCFMembers(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	groupID, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body CFMemberBatchMoveBody
	if err := decodeBodyFields("openflare_cf_members_batch_move", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	ids, err := parseRecordIDList(body.MemberIDs, "member_ids must contain positive decimal member IDs")
	if err != nil {
		return nil, invalidArguments(err)
	}
	targetGroupID, err := recordID(map[string]string{"target_group_id": body.TargetGroupID}, "target_group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := cloudflare.BatchMoveMembers(ctx, groupID, cloudflare.MemberBatchMoveInput{
		MemberIDs:     ids,
		TargetGroupID: targetGroupID,
	}); err != nil {
		return nil, resourceFailure(ctx, "batch move cloudflare members", err)
	}
	return CFResourceState{Count: len(ids), State: "moved"}, nil
}

func runBatchCFMembers(
	ctx context.Context,
	operationID string,
	input map[string]string,
	state string,
	actionLabel string,
	fn func(context.Context, uint, []uint) error,
) (any, *operationError) {
	groupID, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body CFMemberBatchIDsBody
	if err := decodeBodyFields(operationID, input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	ids, err := parseRecordIDList(body.MemberIDs, "member_ids must contain positive decimal member IDs")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := fn(ctx, groupID, ids); err != nil {
		return nil, resourceFailure(ctx, actionLabel, err)
	}
	return CFResourceState{Count: len(ids), State: state}, nil
}

// @ID openflare_cf_members_batch_delete
// @Summary Batch remove Cloudflare pointing members
// @Description Remove multiple member domains from a Cloudflare pointing group and delete managed DNS records.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Param body body CFMemberBatchIDsBody true "Member IDs to remove"
// @Success 200 {object} OperationResponse{data=CFResourceState}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"cf members-delete","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id}/members/batch-delete [post]
func batchRemoveCFMembers(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	return runBatchCFMembers(ctx, "openflare_cf_members_batch_delete", input, stateDeleted, "batch delete cloudflare members",
		func(ctx context.Context, groupID uint, ids []uint) error {
			return cloudflare.BatchRemoveMembers(ctx, groupID, cloudflare.MemberBatchRemoveInput{MemberIDs: ids})
		},
	)
}

// @ID openflare_cf_members_batch_proxy
// @Summary Batch enable Cloudflare proxy for pointing members
// @Description Enable Cloudflare orange-cloud proxy on multiple member domains and enqueue synchronization.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Decimal pointing group ID"
// @Param body body CFMemberBatchIDsBody true "Member IDs to enable orange-cloud proxy"
// @Success 200 {object} OperationResponse{data=CFResourceState}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"cf members-proxy","scope":"dns:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/cloudflare/groups/{group_id}/members/batch-proxy [post]
func batchProxyCFMembers(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	return runBatchCFMembers(ctx, "openflare_cf_members_batch_proxy", input, "proxy_enabled", "batch enable cloudflare member proxy",
		func(ctx context.Context, groupID uint, ids []uint) error {
			return cloudflare.BatchEnableProxy(ctx, groupID, cloudflare.MemberBatchProxyInput{MemberIDs: ids})
		},
	)
}
