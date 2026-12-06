// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/waf"
)

// IPGroupWriteBody defines fields for creating or updating a WAF IP group.
type IPGroupWriteBody struct {
	// Display name for the IP group.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Group mode: manual, automatic, or subscription.
	Type string `json:"type" binding:"required" enums:"manual,automatic,subscription"`
	// Whether the IP group is active.
	Enabled bool `json:"enabled" binding:"required"`
	// Manual IP addresses or CIDRs when type is manual.
	IPList []string `json:"ip_list,omitempty"`
	// Automatic expression rule configuration object when type is automatic.
	AutoConfig map[string]any `json:"auto_config,omitempty" swaggertype:"object"`
	// Public HTTP/HTTPS subscription URL when type is subscription (write-only; omitted from reads).
	SubscriptionURL string `json:"subscription_url,omitempty" maxLength:"2048"`
	// Subscription payload format (text or json) when type is subscription.
	SubscriptionFormat string `json:"subscription_format,omitempty" enums:"text,json"`
	// JSON mapping expression when subscription_format is json.
	SubscriptionMappingRule string `json:"subscription_mapping_rule,omitempty" maxLength:"512"`
	// Sync interval in minutes (1 to 43200; defaults to 1440).
	SyncIntervalMinutes int `json:"sync_interval_minutes,omitempty" minimum:"1" maximum:"43200"`
}

// IPGroupAutoTestBody tests an automatic IP group expression configuration against recent logs.
type IPGroupAutoTestBody struct {
	// Automatic rule configuration object ({lookback, ttl, rules}).
	AutoConfig map[string]any `json:"auto_config" binding:"required" swaggertype:"object"`
}

// IPGroupWriteResult confirms a saved WAF IP group without echoing subscription URLs.
type IPGroupWriteResult struct {
	Group IPGroupSummary `json:"group"`
	State string         `json:"state"`
}

// IPGroupDeleted confirms deletion of an unreferenced IP group.
type IPGroupDeleted struct {
	GroupID string `json:"group_id"`
	State   string `json:"state"`
}

// IPGroupSyncOutput reports the result of manually syncing a WAF IP group.
type IPGroupSyncOutput struct {
	Group      IPGroupSummary `json:"group"`
	IPCount    int            `json:"ip_count"`
	SyncedAt   string         `json:"synced_at"`
	NextSyncAt string         `json:"next_sync_at"`
	Status     string         `json:"status"`
	Message    string         `json:"message"`
}

func registerIPGroupBindings(handlers map[string]operationFunc) {
	handlers["openflare_ip_group_list"] = listIPGroups
	handlers["openflare_ip_group_get"] = getIPGroup
	handlers["openflare_ip_group_create"] = createIPGroup
	handlers["openflare_ip_group_update"] = updateIPGroup
	handlers["openflare_ip_group_delete"] = deleteIPGroup
	handlers["openflare_ip_group_sync"] = syncIPGroup
	handlers["openflare_ip_group_test"] = testIPGroupAuto
}

// IPGroupSummary reports group metadata without subscription credentials.
type IPGroupSummary struct {
	GroupID        string `json:"group_id"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	Enabled        bool   `json:"enabled"`
	EntryCount     int    `json:"entry_count"`
	SyncedCount    int    `json:"synced_entry_count"`
	FlowReferences int    `json:"flow_reference_count"`
	LastSyncedAt   string `json:"last_synced_at,omitempty"`
	NextSyncAt     string `json:"next_sync_at,omitempty"`
	LastSyncStatus string `json:"last_sync_status,omitempty"`
}

// IPGroupList contains summaries without individual entries.
type IPGroupList struct {
	Results []IPGroupSummary `json:"results"`
}

// IPGroupDetails includes both configured and synchronized entries.
type IPGroupDetails struct {
	Group   IPGroupSummary         `json:"group"`
	Entries []string               `json:"entries"`
	Synced  []waf.IPGroupExtIPView `json:"synced_entries"`
}

func summarizeIPGroup(group waf.IPGroupView) IPGroupSummary {
	return IPGroupSummary{
		GroupID: decimalID(group.ID), Name: group.Name, Type: group.Type, Enabled: group.Enabled,
		EntryCount: len(group.IPList), SyncedCount: len(group.ExtIPs), FlowReferences: group.ReferencedByRuleCount,
		LastSyncedAt: group.LastSyncedAt, NextSyncAt: group.NextSyncAt, LastSyncStatus: group.LastSyncStatus,
	}
}

// @ID openflare_ip_group_list
// @Summary List WAF IP groups
// @Description Read IP group IDs, entry counts, flow reference counts, and synchronization status. Use openflare_ip_group_get to read the entries of a selected group.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=IPGroupList}
// @Failure 401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"ip-group list","scope":"security:read","effect":"read"}
// @Router /api/v1/automation/waf/ip-groups [get]
func listIPGroups(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	groups, err := waf.ListIPGroups(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "list IP groups", err)
	}
	result := IPGroupList{Results: make([]IPGroupSummary, 0, len(groups))}
	for _, group := range groups {
		result.Results = append(result.Results, summarizeIPGroup(group))
	}
	return result, nil
}

// @ID openflare_ip_group_get
// @Summary Read entries of a WAF IP group
// @Description Return manual IP addresses and CIDRs, synchronized entries, and refresh status. Subscription URLs and source configurations are omitted.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "IP group ID from openflare_ip_group_list"
// @Success 200 {object} OperationResponse{data=IPGroupDetails}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"ip-group get","scope":"security:read","effect":"read","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/ip-groups/{group_id} [get]
func getIPGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	group, err := waf.GetIPGroup(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get IP group", err)
	}
	return IPGroupDetails{Group: summarizeIPGroup(*group), Entries: group.IPList, Synced: group.ExtIPs}, nil
}

func mapIPGroupInput(body IPGroupWriteBody) (waf.IPGroupInput, error) {
	var autoRaw json.RawMessage
	if body.AutoConfig != nil {
		encoded, err := json.Marshal(body.AutoConfig)
		if err != nil {
			return waf.IPGroupInput{}, err
		}
		autoRaw = encoded
	}
	return waf.IPGroupInput{
		Name: body.Name, Type: body.Type, Enabled: body.Enabled, IPList: body.IPList,
		AutoConfig: autoRaw, SubscriptionURL: body.SubscriptionURL,
		SubscriptionFormat: body.SubscriptionFormat, SubscriptionMappingRule: body.SubscriptionMappingRule,
		SyncIntervalMinutes: body.SyncIntervalMinutes,
	}, nil
}

// @ID openflare_ip_group_create
// @Summary Create a WAF IP group
// @Description Create a manual, automatic, or subscription WAF IP group. Subscription URLs are write-only and omitted from reads.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body IPGroupWriteBody true "WAF IP group configuration"
// @Success 200 {object} OperationResponse{data=IPGroupWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"ip-group create","scope":"security:write","effect":"write"}
// @Router /api/v1/automation/waf/ip-groups [post]
func createIPGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body IPGroupWriteBody
	if err := decodeBodyFields("openflare_ip_group_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	req, err := mapIPGroupInput(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	created, err := waf.CreateIPGroup(ctx, req)
	if err != nil {
		return nil, resourceFailure(ctx, "create IP group", err)
	}
	return IPGroupWriteResult{Group: summarizeIPGroup(*created), State: savedState}, nil
}

// @ID openflare_ip_group_update
// @Summary Update a WAF IP group
// @Description Replace the configuration of an existing WAF IP group.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "IP group ID from openflare_ip_group_list"
// @Param body body IPGroupWriteBody true "Updated WAF IP group configuration"
// @Success 200 {object} OperationResponse{data=IPGroupWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"ip-group update","scope":"security:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/ip-groups/{group_id} [patch]
func updateIPGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body IPGroupWriteBody
	if err := decodeBodyFields("openflare_ip_group_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	req, err := mapIPGroupInput(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	updated, err := waf.UpdateIPGroup(ctx, id, req)
	if err != nil {
		return nil, resourceFailure(ctx, "update IP group", err)
	}
	return IPGroupWriteResult{Group: summarizeIPGroup(*updated), State: savedState}, nil
}

// @ID openflare_ip_group_delete
// @Summary Delete an unused WAF IP group
// @Description Delete a WAF IP group. Fails with conflict while any WAF flow references it.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "IP group ID from openflare_ip_group_list"
// @Success 200 {object} OperationResponse{data=IPGroupDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"ip-group delete","scope":"security:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/ip-groups/{group_id} [delete]
func deleteIPGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := waf.DeleteIPGroup(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete IP group", err)
	}
	return IPGroupDeleted{GroupID: decimalID(id), State: savedState}, nil
}

// @ID openflare_ip_group_sync
// @Summary Synchronize an automatic or subscription WAF IP group
// @Description Execute an immediate refresh of an automatic or subscription WAF IP group. Manual groups are rejected.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "IP group ID from openflare_ip_group_list"
// @Success 200 {object} OperationResponse{data=IPGroupSyncOutput}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"ip-group sync","scope":"security:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/ip-groups/{group_id}/sync [post]
func syncIPGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	res, err := waf.SyncIPGroup(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "sync IP group", err)
	}
	return IPGroupSyncOutput{
		Group: summarizeIPGroup(res.Group), IPCount: res.IPCount, SyncedAt: res.SyncedAt,
		NextSyncAt: res.NextSyncAt, Status: res.Status, Message: res.Message,
	}, nil
}

// @ID openflare_ip_group_test
// @Summary Test automatic WAF IP group rules
// @Description Evaluate an automatic IP group expression configuration against recent access logs without saving a group.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body IPGroupAutoTestBody true "Automatic IP group rule configuration"
// @Success 200 {object} OperationResponse{data=waf.IPGroupAutoTestResult}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"ip-group test","scope":"security:write","effect":"write"}
// @Router /api/v1/automation/waf/ip-groups/test [post]
func testIPGroupAuto(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body IPGroupAutoTestBody
	if err := decodeBodyFields("openflare_ip_group_test", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	encoded, err := json.Marshal(body.AutoConfig)
	if err != nil {
		return nil, invalidArguments(err)
	}
	res, err := waf.TestIPGroupAutoConfig(ctx, waf.IPGroupAutoTestInput{AutoConfig: encoded})
	if err != nil {
		return nil, resourceFailure(ctx, "test IP group auto config", err)
	}
	return res, nil
}
