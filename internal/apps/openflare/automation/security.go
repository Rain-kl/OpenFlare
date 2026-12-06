// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/waf"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// WAFRuleSummary describes a WAF flow without its internal visual graph payload.
type WAFRuleSummary struct {
	FlowID           string   `json:"flow_id"`
	Name             string   `json:"name"`
	Enabled          bool     `json:"enabled"`
	Global           bool     `json:"global"`
	Revision         uint64   `json:"revision"`
	AppliedSiteIDs   []string `json:"applied_site_ids"`
	AppliedSiteCount int      `json:"applied_site_count"`
	CreatedAt        string   `json:"created_at"`
	UpdatedAt        string   `json:"updated_at"`
}

// WAFRuleWriteResult confirms a saved WAF flow metadata update.
type WAFRuleWriteResult struct {
	Flow  WAFRuleSummary `json:"flow"`
	State string         `json:"state"`
}

// WAFRuleDeleted confirms removal of a non-global WAF flow.
type WAFRuleDeleted struct {
	FlowID string `json:"flow_id"`
	State  string `json:"state"`
}

// WAFRuleSitesRemoved reports how many site bindings were removed from a WAF flow.
type WAFRuleSitesRemoved struct {
	FlowID       string `json:"flow_id"`
	RemovedCount int64  `json:"removed_count"`
	State        string `json:"state"`
}

// SiteWAFFlowsResult reports the ordered non-global WAF flow bindings for one site.
type SiteWAFFlowsResult struct {
	SiteID       string   `json:"site_id"`
	BoundFlowIDs []string `json:"bound_flow_ids"`
	State        string   `json:"state"`
}

// WAFRuleCreateBody defines fields to create a WAF flow.
type WAFRuleCreateBody struct {
	// Display name for the WAF flow.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
}

// WAFRuleMetaBody defines fields to rename or toggle a WAF flow.
type WAFRuleMetaBody struct {
	// Display name for the WAF flow.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Whether the WAF flow is active.
	Enabled bool `json:"enabled" binding:"required"`
}

// WAFRuleRemoveSitesBody specifies sites to detach from a WAF flow.
type WAFRuleRemoveSitesBody struct {
	// Decimal site record IDs to remove from this flow.
	SiteIDs []string `json:"site_ids" binding:"required"`
}

// SiteReplaceWAFBody replaces all explicit WAF flow bindings for a site in execution order.
type SiteReplaceWAFBody struct {
	// Ordered decimal WAF flow IDs to bind to the site (empty array clears explicit bindings).
	FlowIDs []string `json:"flow_ids" binding:"required"`
}

// WhitelistEntrySummary describes a global WAF request whitelist rule.
type WhitelistEntrySummary struct {
	EntryID   string `json:"entry_id"`
	Domain    string `json:"domain"`
	PathMatch string `json:"path_match"`
	Path      string `json:"path"`
}

// WhitelistList wraps global WAF request whitelist rules.
type WhitelistList struct {
	Results []WhitelistEntrySummary `json:"results"`
}

// WhitelistWriteResult confirms a saved global whitelist entry.
type WhitelistWriteResult struct {
	Entry WhitelistEntrySummary `json:"entry"`
	State string                `json:"state"`
}

// WhitelistDeleted confirms removal of a global whitelist entry.
type WhitelistDeleted struct {
	EntryID string `json:"entry_id"`
	State   string `json:"state"`
}

// AttackLogsResult wraps paginated WAF attack inspection logs.
type AttackLogsResult struct {
	Total   int64                `json:"total"`
	Results []waf.AttackLogEntry `json:"results"`
}

// AttackEventsResult wraps paginated aggregated WAF attack events.
type AttackEventsResult struct {
	Total   int64                       `json:"total"`
	Results []model.OpenFlareAttackEvent `json:"results"`
}

func registerSecurityBindings(handlers map[string]operationFunc) {
	handlers["openflare_waf_list"] = listWAFFlows
	handlers["openflare_waf_get"] = getWAFFlow
	handlers["openflare_waf_create"] = createWAFFlow
	handlers["openflare_waf_update_meta"] = updateWAFFlowMeta
	handlers["openflare_waf_delete"] = deleteWAFFlow
	handlers["openflare_waf_replace_site_flows"] = replaceSiteWAFFlows
	handlers["openflare_waf_remove_sites"] = removeWAFFlowSites
	handlers["openflare_site_set_waf"] = setSiteWAF
	handlers["openflare_attack_group_list"] = listAttackGroups
	handlers["openflare_attack_group_create"] = createAttackGroup
	handlers["openflare_attack_group_update"] = updateAttackGroup
	handlers["openflare_attack_group_delete"] = deleteAttackGroup
	handlers["openflare_whitelist_list"] = listWhitelist
	handlers["openflare_whitelist_create"] = createWhitelist
	handlers["openflare_whitelist_update"] = updateWhitelist
	handlers["openflare_whitelist_delete"] = deleteWhitelist
	handlers["openflare_attack_events_list"] = listAttackEventsOp
	handlers["openflare_attack_logs_list"] = listAttackLogsOp
	handlers["openflare_attack_log_request"] = getAttackLogRequestOp
}

// WAFFlow identifies a flow that can be applied to sites.
type WAFFlow struct {
	FlowID  string `json:"flow_id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Global  bool   `json:"global"`
}

// WAFFlowList contains available flows and optional ordered site bindings.
type WAFFlowList struct {
	Results      []WAFFlow `json:"results"`
	BoundFlowIDs []string  `json:"bound_flow_ids"`
}

// SiteWAFBody selects the desired state of one binding.
type SiteWAFBody struct {
	// True appends the flow if absent; false removes only this flow.
	Bound bool `json:"bound" binding:"required"`
}

// @ID openflare_waf_list
// @Summary List WAF flows and optionally website bindings
// @Description Discover existing WAF flows by name and ID. Supply site_id to read the site's explicit flow IDs in execution order. Enabled global flows apply independently of site bindings.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param site_id query string false "Site record ID from openflare_site_list"
// @Success 200 {object} OperationResponse{data=WAFFlowList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"waf list","scope":"security:read","effect":"read","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/flows [get]
func listWAFFlows(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	result := WAFFlowList{Results: make([]WAFFlow, 0), BoundFlowIDs: make([]string, 0)}
	if _, supplied := input["site_id"]; supplied {
		siteID, err := recordID(input, "site_id")
		if err != nil {
			return nil, invalidArguments(err)
		}
		if _, err = cpsite.GetProxyRouteByID(ctx, siteID); err != nil {
			return nil, resourceFailure(ctx, "list site WAF flows", err)
		}
		ids, err := waf.ListSiteRuleGroupIDs(ctx, siteID)
		if err != nil {
			return nil, resourceFailure(ctx, "list site WAF flows", err)
		}
		for _, id := range ids {
			result.BoundFlowIDs = append(result.BoundFlowIDs, decimalID(id))
		}
	}
	flows, err := cpsecurity.ListWAFRuleGroups(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list WAF flows", err)
	}
	for _, flow := range flows {
		result.Results = append(result.Results, WAFFlow{FlowID: decimalID(flow.ID), Name: flow.Name, Enabled: flow.Enabled, Global: flow.IsGlobal})
	}
	return result, nil
}

// @ID openflare_site_set_waf
// @Summary Bind or unbind one WAF flow on a website
// @Description Append one existing non-global WAF flow or remove its binding. Other flows retain their order. A disabled flow remains disabled. Pass flow_id from openflare_waf_list, not an attack protection group ID.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param site_id path string true "Site record ID from openflare_site_list"
// @Param flow_id path string true "WAF flow ID from openflare_waf_list"
// @Param body body SiteWAFBody true "Whether the flow should be bound"
// @Success 200 {object} OperationResponse{data=SiteSaved}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"site set-waf","scope":"security:write","effect":"write","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"},"flow_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/sites/{site_id}/waf/{flow_id} [patch]
func setSiteWAF(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	siteID, err := recordID(input, "site_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	flowID, err := recordID(input, "flow_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	err = cpsecurity.SetWAFSiteRuleGroup(ctx, siteID, flowID, input["bound"] == boolTrueString)
	if errors.Is(err, cpsecurity.ErrWAFGroupGlobal) {
		return nil, &operationError{http.StatusConflict, "GLOBAL_WAF_FLOW", err.Error()}
	}
	return siteSaved(ctx, siteID, "set site WAF flow", err)
}

// AttackGroup describes the category levels and rule overrides used by a WAF flow.
type AttackGroup struct {
	GroupID       string            `json:"group_id"`
	Name          string            `json:"name"`
	Levels        map[string]string `json:"levels"`
	RuleOverrides map[string]string `json:"rule_overrides"`
}

// AttackGroupList contains existing attack protection groups.
type AttackGroupList struct {
	Results []AttackGroup `json:"results"`
}

// AttackGroupSaved confirms the configuration stored on the controller.
type AttackGroupSaved struct {
	Group AttackGroup `json:"group"`
	State string      `json:"state"`
}

// AttackGroupDeleted identifies the group removed from the controller.
type AttackGroupDeleted struct {
	GroupID string `json:"group_id"`
	State   string `json:"state"`
}

func summarizeAttackGroup(item cpsecurity.AttackGroup) AttackGroup {
	return AttackGroup{GroupID: decimalID(item.ID), Name: item.Name, Levels: item.Levels, RuleOverrides: item.RuleOverrides}
}

// @ID openflare_attack_group_list
// @Summary List attack protection rule groups
// @Description Read group IDs, category levels, and per-rule overrides. WAF flows reference these groups through security check nodes; website bindings use flow IDs.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=AttackGroupList}
// @Failure 401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"attack-group list","scope":"security:read","effect":"read"}
// @Router /api/v1/automation/waf/attack-groups [get]
func listAttackGroups(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	items, err := cpsecurity.ListAttackGroups(ctx, nil)
	if err != nil {
		return nil, operationFailed(ctx, "list attack protection groups", err)
	}
	result := AttackGroupList{Results: make([]AttackGroup, 0, len(items))}
	for _, item := range items {
		result.Results = append(result.Results, summarizeAttackGroup(item))
	}
	return result, nil
}

// @ID openflare_attack_group_create
// @Summary Create an attack protection rule group
// @Description Create a group for use in WAF security check nodes. This operation does not attach the group to a flow or a site.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body waf.AttackGroupInput true "Attack protection group"
// @Success 200 {object} OperationResponse{data=AttackGroupSaved}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"attack-group create","scope":"security:write","effect":"write"}
// @Router /api/v1/automation/waf/attack-groups [post]
func createAttackGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	return writeAttackGroup(ctx, "openflare_attack_group_create", 0, input)
}

// @ID openflare_attack_group_update
// @Summary Update an attack protection rule group
// @Description Replace the name and category levels. Omitted categories are disabled. Omit rule_overrides to keep existing per-rule settings; an empty object clears them. Changes affect all WAF flows that use this group.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Attack protection group ID from openflare_attack_group_list"
// @Param body body waf.AttackGroupInput true "Replacement group settings"
// @Success 200 {object} OperationResponse{data=AttackGroupSaved}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"attack-group update","scope":"security:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/attack-groups/{group_id} [patch]
func updateAttackGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	return writeAttackGroup(ctx, "openflare_attack_group_update", id, input)
}

func writeAttackGroup(ctx context.Context, operation string, id uint, input map[string]string) (any, *operationError) {
	var body waf.AttackGroupInput
	if err := decodeBodyFields(operation, input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	item, err := waf.SaveAttackGroup(ctx, id, body)
	if err != nil {
		var validation *waf.RuleValidationError
		if errors.As(err, &validation) {
			return nil, invalidArguments(validation)
		}
		return nil, resourceFailure(ctx, operation, err)
	}
	return AttackGroupSaved{Group: summarizeAttackGroup(*item), State: savedState}, nil
}

// @ID openflare_attack_group_delete
// @Summary Delete an unused attack protection rule group
// @Description Delete the selected group. Deletion is rejected while any WAF flow references it, including disabled and global flows.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param group_id path string true "Attack protection group ID from openflare_attack_group_list"
// @Success 200 {object} OperationResponse{data=AttackGroupDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"attack-group delete","scope":"security:write","effect":"write","parameters":{"group_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/attack-groups/{group_id} [delete]
func deleteAttackGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "group_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := waf.DeleteAttackGroup(ctx, id); err != nil {
		if errors.Is(err, cpsecurity.ErrAttackGroupReferenced) {
			return nil, &operationError{http.StatusConflict, "ATTACK_GROUP_REFERENCED", "Remove the group's references from WAF flows before deleting it."}
		}
		return nil, resourceFailure(ctx, "delete attack protection group", err)
	}
	return AttackGroupDeleted{GroupID: decimalID(id), State: savedState}, nil
}

func summarizeWAFRule(view *waf.RuleView) WAFRuleSummary {
	siteIDs := make([]string, 0, len(view.AppliedSiteIDs))
	for _, id := range view.AppliedSiteIDs {
		siteIDs = append(siteIDs, decimalID(id))
	}
	return WAFRuleSummary{
		FlowID: decimalID(view.ID), Name: view.Name, Enabled: view.Enabled, Global: view.IsGlobal,
		Revision: view.Revision, AppliedSiteIDs: siteIDs, AppliedSiteCount: view.AppliedSiteCount,
		CreatedAt: view.CreatedAt, UpdatedAt: view.UpdatedAt,
	}
}

func summarizeWhitelistEntry(view waf.WhitelistEntryView) WhitelistEntrySummary {
	return WhitelistEntrySummary{
		EntryID: decimalID(view.ID), Domain: view.Domain, PathMatch: view.PathMatch, Path: view.Path,
	}
}

// @ID openflare_waf_get
// @Summary Get metadata and site bindings for one WAF flow
// @Description Return WAF flow metadata, revision, and bound site IDs without raw visual graph payloads.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param flow_id path string true "WAF flow ID from openflare_waf_list"
// @Success 200 {object} OperationResponse{data=WAFRuleSummary}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"waf get","scope":"security:read","effect":"read","parameters":{"flow_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/flows/{flow_id} [get]
func getWAFFlow(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "flow_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := waf.GetRule(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get WAF flow", err)
	}
	return summarizeWAFRule(view), nil
}

// @ID openflare_waf_create
// @Summary Create a new WAF flow
// @Description Create an orchestrated WAF flow with a default starting graph. Configure the visual flow graph in the web console.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body WAFRuleCreateBody true "New WAF flow settings"
// @Success 200 {object} OperationResponse{data=WAFRuleWriteResult}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"waf create","scope":"security:write","effect":"write"}
// @Router /api/v1/automation/waf/flows [post]
func createWAFFlow(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body WAFRuleCreateBody
	if err := decodeBodyFields("openflare_waf_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	view, err := waf.CreateRule(ctx, waf.CreateRuleInput{Name: body.Name})
	if err != nil {
		return nil, resourceFailure(ctx, "create WAF flow", err)
	}
	return WAFRuleWriteResult{Flow: summarizeWAFRule(view), State: savedState}, nil
}

// @ID openflare_waf_update_meta
// @Summary Rename or toggle a WAF flow
// @Description Update the display name and enabled state of a WAF flow without altering its rule graph.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param flow_id path string true "WAF flow ID from openflare_waf_list"
// @Param body body WAFRuleMetaBody true "Updated WAF flow metadata"
// @Success 200 {object} OperationResponse{data=WAFRuleWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"waf update-meta","scope":"security:write","effect":"write","parameters":{"flow_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/flows/{flow_id} [patch]
func updateWAFFlowMeta(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "flow_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body WAFRuleMetaBody
	if err := decodeBodyFields("openflare_waf_update_meta", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	view, err := waf.UpdateRuleMeta(ctx, id, waf.UpdateRuleMetaInput{Name: body.Name, Enabled: body.Enabled})
	if err != nil {
		return nil, resourceFailure(ctx, "update WAF flow metadata", err)
	}
	return WAFRuleWriteResult{Flow: summarizeWAFRule(view), State: savedState}, nil
}

// @ID openflare_waf_delete
// @Summary Delete a non-global WAF flow
// @Description Delete a non-global WAF flow and its site bindings. The global WAF flow cannot be deleted.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param flow_id path string true "WAF flow ID from openflare_waf_list"
// @Success 200 {object} OperationResponse{data=WAFRuleDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"waf delete","scope":"security:write","effect":"write","parameters":{"flow_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/flows/{flow_id} [delete]
func deleteWAFFlow(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "flow_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := waf.DeleteRuleGroup(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete WAF flow", err)
	}
	return WAFRuleDeleted{FlowID: decimalID(id), State: savedState}, nil
}

// @ID openflare_waf_replace_site_flows
// @Summary Replace ordered WAF flow bindings on a website
// @Description Replace all explicit non-global WAF flow bindings on a website in execution order.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param site_id path string true "Site record ID from openflare_site_list"
// @Param body body SiteReplaceWAFBody true "Ordered WAF flow IDs"
// @Success 200 {object} OperationResponse{data=SiteWAFFlowsResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"site replace-waf","scope":"security:write","effect":"write","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"},"flow_ids":{"minItems":0,"maxItems":100}}}
// @Router /api/v1/automation/sites/{site_id}/waf [patch]
func replaceSiteWAFFlows(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	siteID, err := recordID(input, "site_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body SiteReplaceWAFBody
	if err := decodeBodyFields("openflare_waf_replace_site_flows", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	flowIDs, err := parseRecordIDList(body.FlowIDs, "flow_ids must contain positive decimal WAF flow IDs")
	if err != nil {
		return nil, invalidArguments(err)
	}
	res, err := waf.ReplaceSiteRuleGroups(ctx, siteID, flowIDs)
	if err != nil {
		return nil, resourceFailure(ctx, "replace site WAF flows", err)
	}
	bound := make([]string, 0, len(res.AppliedIDs))
	for _, id := range res.AppliedIDs {
		bound = append(bound, decimalID(id))
	}
	return SiteWAFFlowsResult{SiteID: decimalID(siteID), BoundFlowIDs: bound, State: savedState}, nil
}

// @ID openflare_waf_remove_sites
// @Summary Detach websites from a non-global WAF flow
// @Description Remove one or more website bindings from a non-global WAF flow.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param flow_id path string true "WAF flow ID from openflare_waf_list"
// @Param body body WAFRuleRemoveSitesBody true "Site IDs to detach"
// @Success 200 {object} OperationResponse{data=WAFRuleSitesRemoved}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"waf remove-sites","scope":"security:write","effect":"write","parameters":{"flow_id":{"pattern":"^[1-9][0-9]{0,18}$"},"site_ids":{"minItems":1,"maxItems":200}}}
// @Router /api/v1/automation/waf/flows/{flow_id}/sites/remove [post]
func removeWAFFlowSites(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	flowID, err := recordID(input, "flow_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body WAFRuleRemoveSitesBody
	if err := decodeBodyFields("openflare_waf_remove_sites", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	siteIDs, err := parseRecordIDList(body.SiteIDs, "site_ids must contain positive decimal site IDs")
	if err != nil {
		return nil, invalidArguments(err)
	}
	res, err := waf.RemoveRuleGroupSites(ctx, flowID, siteIDs)
	if err != nil {
		return nil, resourceFailure(ctx, "remove sites from WAF flow", err)
	}
	return WAFRuleSitesRemoved{FlowID: decimalID(flowID), RemovedCount: res.RemovedCount, State: savedState}, nil
}

// @ID openflare_whitelist_list
// @Summary List global WAF request whitelist rules
// @Description Return all global host-and-path exemptions that bypass WAF flows.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=WhitelistList}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"whitelist list","scope":"security:read","effect":"read"}
// @Router /api/v1/automation/waf/whitelist [get]
func listWhitelist(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	entries, err := waf.ListWhitelistEntries(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "list WAF whitelist", err)
	}
	results := make([]WhitelistEntrySummary, 0, len(entries))
	for _, entry := range entries {
		results = append(results, summarizeWhitelistEntry(entry))
	}
	return WhitelistList{Results: results}, nil
}

// @ID openflare_whitelist_create
// @Summary Create a global WAF request whitelist rule
// @Description Add a host and path rule that exempts matching requests from global and site WAF flows.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body waf.WhitelistEntryInput true "Whitelist rule"
// @Success 200 {object} OperationResponse{data=WhitelistWriteResult}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"whitelist create","scope":"security:write","effect":"write"}
// @Router /api/v1/automation/waf/whitelist [post]
func createWhitelist(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body waf.WhitelistEntryInput
	if err := decodeBodyFields("openflare_whitelist_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	entry, err := waf.SaveWhitelistEntry(ctx, 0, body)
	if err != nil {
		return nil, resourceFailure(ctx, "create WAF whitelist entry", err)
	}
	return WhitelistWriteResult{Entry: summarizeWhitelistEntry(*entry), State: savedState}, nil
}

// @ID openflare_whitelist_update
// @Summary Update a global WAF request whitelist rule
// @Description Replace the domain, path match mode, or path pattern of an existing global WAF whitelist rule.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param entry_id path string true "Whitelist entry ID from openflare_whitelist_list"
// @Param body body waf.WhitelistEntryInput true "Updated whitelist rule"
// @Success 200 {object} OperationResponse{data=WhitelistWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"whitelist update","scope":"security:write","effect":"write","parameters":{"entry_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/whitelist/{entry_id} [patch]
func updateWhitelist(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "entry_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body waf.WhitelistEntryInput
	if err := decodeBodyFields("openflare_whitelist_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	entry, err := waf.SaveWhitelistEntry(ctx, id, body)
	if err != nil {
		return nil, resourceFailure(ctx, "update WAF whitelist entry", err)
	}
	return WhitelistWriteResult{Entry: summarizeWhitelistEntry(*entry), State: savedState}, nil
}

// @ID openflare_whitelist_delete
// @Summary Delete a global WAF request whitelist rule
// @Description Remove a global WAF request whitelist rule by ID.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param entry_id path string true "Whitelist entry ID from openflare_whitelist_list"
// @Success 200 {object} OperationResponse{data=WhitelistDeleted}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"whitelist delete","scope":"security:write","effect":"write","parameters":{"entry_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/whitelist/{entry_id} [delete]
func deleteWhitelist(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "entry_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := waf.DeleteWhitelistEntry(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete WAF whitelist entry", err)
	}
	return WhitelistDeleted{EntryID: decimalID(id), State: savedState}, nil
}

func buildAttackFilter(input map[string]string, defaultAction string) (model.OpenFlareAccessLogQuery, error) {
	var sinceUnix, untilUnix int64
	if raw := input["since"]; raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return model.OpenFlareAccessLogQuery{}, errors.New("since must be an RFC3339 timestamp")
		}
		sinceUnix = t.Unix()
	}
	if raw := input["until"]; raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return model.OpenFlareAccessLogQuery{}, errors.New("until must be an RFC3339 timestamp")
		}
		untilUnix = t.Unix()
	}
	q := waf.AttackLogQuery{
		Page: inputInt(input, "page"), PageSize: inputInt(input, "page_size"),
		RemoteAddr: input["remote_addr"], Host: input["host"], NodeID: input["node_id"],
		Action: input["action"], Since: sinceUnix, Until: untilUnix, Exact: input["exact"] == boolTrueString,
	}
	return q.Filter(defaultAction, time.Now().UTC())
}

// @ID openflare_attack_events_list
// @Summary List aggregated WAF attack events
// @Description Group blocked or observed WAF events by source IP, host, and 5-minute window.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param page query integer false "Zero-based page index" minimum(0) maximum(1000000) default(0)
// @Param page_size query integer false "Records per page" minimum(1) maximum(100) default(25)
// @Param remote_addr query string false "Source IP filter" maxlength(128)
// @Param host query string false "Hostname filter" maxlength(253)
// @Param node_id query string false "Node registration ID filter" maxlength(64)
// @Param action query string false "Filter by WAF action (all, blocked, observed)" Enums(all,blocked,observed)
// @Param since query string false "Inclusive RFC3339 start timestamp" maxlength(35)
// @Param until query string false "Exclusive RFC3339 end timestamp" maxlength(35)
// @Param exact query boolean false "Match exact host and source IP" default(false)
// @Success 200 {object} OperationResponse{data=AttackEventsResult}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"attack-events list","scope":"security:read","effect":"read"}
// @Router /api/v1/automation/waf/attack-events [get]
func listAttackEventsOp(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	filter, err := buildAttackFilter(input, "blocked")
	if err != nil {
		return nil, invalidArguments(err)
	}
	res, err := waf.ListAttackEvents(ctx, filter)
	if err != nil {
		return nil, operationFailed(ctx, "list attack events", err)
	}
	return AttackEventsResult{Total: res.Total, Results: res.Results}, nil
}

// @ID openflare_attack_logs_list
// @Summary List individual WAF attack inspection logs
// @Description Return individual WAF blocking and observation log records.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param page query integer false "Zero-based page index" minimum(0) maximum(1000000) default(0)
// @Param page_size query integer false "Records per page" minimum(1) maximum(100) default(25)
// @Param remote_addr query string false "Source IP filter" maxlength(128)
// @Param host query string false "Hostname filter" maxlength(253)
// @Param node_id query string false "Node registration ID filter" maxlength(64)
// @Param action query string false "Filter by WAF action (all, blocked, observed)" Enums(all,blocked,observed)
// @Param since query string false "Inclusive RFC3339 start timestamp" maxlength(35)
// @Param until query string false "Exclusive RFC3339 end timestamp" maxlength(35)
// @Param exact query boolean false "Match exact host and source IP" default(false)
// @Success 200 {object} OperationResponse{data=AttackLogsResult}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"attack-logs list","scope":"security:read","effect":"read"}
// @Router /api/v1/automation/waf/attack-logs [get]
func listAttackLogsOp(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	filter, err := buildAttackFilter(input, "all")
	if err != nil {
		return nil, invalidArguments(err)
	}
	res, err := waf.ListAttackLogs(ctx, filter)
	if err != nil {
		return nil, operationFailed(ctx, "list attack logs", err)
	}
	return AttackLogsResult{Total: res.Total, Results: res.Results}, nil
}

var sensitiveHTTPHeaderLine = regexp.MustCompile(`(?im)^(authorization|cookie|set-cookie|proxy-authorization|x-api-key|x-access-token):.*$`)

// @ID openflare_attack_log_request
// @Summary Get the redacted HTTP request preview for an attack log record
// @Description Return the reconstructed HTTP request captured for one WAF attack log record, with credential header values redacted.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param log_id path string true "Attack log record ID from openflare_attack_logs_list"
// @Param node_id query string true "Node registration ID from the log record" maxlength(64)
// @Param logged_at query string true "Record timestamp in RFC3339 from the log record" maxlength(35)
// @Success 200 {object} OperationResponse{data=waf.AttackLogRequestResult}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"attack-logs get-request","scope":"security:read","effect":"read","parameters":{"log_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/attack-logs/{log_id}/request [get]
func getAttackLogRequestOp(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := strconv.ParseUint(input["log_id"], 10, 64)
	if err != nil || id == 0 {
		return nil, invalidArguments(errors.New("log_id must be a positive decimal record ID"))
	}
	ts, err := time.Parse(time.RFC3339, input["logged_at"])
	if err != nil || ts.Unix() < 1 {
		return nil, invalidArguments(errors.New("logged_at must be an RFC3339 timestamp"))
	}
	res, err := waf.GetAttackLogRequest(ctx, id, waf.AttackLogRequestQuery{NodeID: input["node_id"], LoggedAt: ts.Unix()})
	if err != nil {
		return nil, operationFailed(ctx, "get attack log request", err)
	}
	if res == nil {
		return nil, &operationError{http.StatusNotFound, errCodeNotFound, "Attack log request preview was not found."}
	}
	if res.Request != nil && res.Request.Message != "" {
		copied := protocol.WAFRequestPreview{
			Message:     sensitiveHTTPHeaderLine.ReplaceAllString(res.Request.Message, "$1: [REDACTED]"),
			Truncated:   res.Request.Truncated,
			BodyOmitted: res.Request.BodyOmitted,
		}
		return &waf.AttackLogRequestResult{Request: &copied}, nil
	}
	return res, nil
}
