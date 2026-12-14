// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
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

// SiteWAFFlowsResult reports the ordered non-global WAF flow bindings for one site.
type SiteWAFFlowsResult struct {
	SiteID       string   `json:"site_id"`
	BoundFlowIDs []string `json:"bound_flow_ids"`
	State        string   `json:"state"`
}

// WAFRuleMetaBody defines fields to rename or toggle a WAF flow.
type WAFRuleMetaBody struct {
	// Display name for the WAF flow.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Whether the WAF flow is active.
	Enabled bool `json:"enabled" binding:"required"`
}

// SiteSetWAFBody updates WAF flow bindings on one website.
type SiteSetWAFBody struct {
	// Replacement ordered decimal WAF flow IDs (empty array clears explicit site bindings).
	FlowIDs *[]string `json:"flow_ids,omitempty"`
	// Single non-global WAF flow ID to bind to this site.
	AddFlowID string `json:"add_flow_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Single non-global WAF flow ID to unbind from this site.
	RemoveFlowID string `json:"remove_flow_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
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

// WhitelistSaveBody defines create or update fields for a global WAF request whitelist rule.
type WhitelistSaveBody struct {
	// Optional whitelist entry ID; omit to create or supply to replace an existing rule.
	EntryID string `json:"entry_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Exact hostname or a single left-most wildcard label.
	Domain string `json:"domain" binding:"required" maxLength:"253"`
	// Path matching mode: prefix, suffix, regex, or exact.
	PathMatch string `json:"path_match" binding:"required" enums:"prefix,suffix,regex,exact"`
	// Case-sensitive URL path or regular expression (excluding query string).
	Path string `json:"path" binding:"required" maxLength:"1024"`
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

// AttackGroupSaveBody defines create or update fields for an attack protection rule group.
type AttackGroupSaveBody struct {
	// Optional decimal group ID; omit to create or supply to update an existing group.
	GroupID string `json:"group_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Display name for the attack protection group.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"100"`
	// Category-to-level map. Levels are off, observe, essential, balanced, or strict.
	Levels map[string]string `json:"levels" binding:"required"`
	// Decimal CRS rule IDs mapped to off, enabled, or observe. Omit to preserve existing overrides.
	RuleOverrides map[string]string `json:"rule_overrides"`
	// Cumulative raw evidence threshold triggering block (1-1000, default 70). Omit on update to preserve existing threshold.
	BlockThreshold *int `json:"block_threshold" minimum:"1" maximum:"1000"`
}

// WAFAttackLogsOutput wraps aggregated attack events, individual logs, or a redacted request preview.
type WAFAttackLogsOutput struct {
	View    string                      `json:"view"`
	Total   int64                       `json:"total,omitempty"`
	Events  []model.OpenFlareAttackEvent `json:"events,omitempty"`
	Logs    []waf.AttackLogEntry        `json:"logs,omitempty"`
	Request *protocol.WAFRequestPreview `json:"request,omitempty"`
}

func registerSecurityBindings(handlers map[string]operationFunc) {
	handlers["openflare_waf_list"] = listWAFFlows
	handlers["openflare_waf_update_meta"] = updateWAFFlowMeta
	handlers["openflare_site_set_waf"] = setSiteWAF
	handlers["openflare_attack_group_list"] = listAttackGroups
	handlers["openflare_attack_group_save"] = saveAttackGroup
	handlers["openflare_whitelist_list"] = listWhitelist
	handlers["openflare_whitelist_save"] = saveWhitelist
	handlers["openflare_whitelist_delete"] = deleteWhitelist
	handlers["openflare_waf_attack_logs"] = queryWAFAttackLogs
}

// WAFFlow identifies a flow that can be applied to sites.
type WAFFlow struct {
	FlowID  string `json:"flow_id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Global  bool   `json:"global"`
}

// WAFFlowList contains available flows, optional ordered site bindings, and optional single-flow detail.
type WAFFlowList struct {
	Results      []WAFFlow       `json:"results"`
	BoundFlowIDs []string        `json:"bound_flow_ids"`
	Detail       *WAFRuleSummary `json:"detail,omitempty"`
}

// AttackGroup describes the category levels, rule overrides, and block threshold used by a WAF flow.
type AttackGroup struct {
	GroupID        string            `json:"group_id"`
	Name           string            `json:"name"`
	Levels         map[string]string `json:"levels"`
	RuleOverrides  map[string]string `json:"rule_overrides"`
	BlockThreshold uint              `json:"block_threshold"`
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

func summarizeAttackGroup(item cpsecurity.AttackGroup) AttackGroup {
	threshold := item.BlockThreshold
	if threshold == 0 {
		threshold = cpsecurity.DefaultAttackGroupBlockThreshold
	}
	return AttackGroup{
		GroupID:        decimalID(item.ID),
		Name:           item.Name,
		Levels:         item.Levels,
		RuleOverrides:  item.RuleOverrides,
		BlockThreshold: threshold,
	}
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

func boundFlowIDStrings(ids []uint) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, decimalID(id))
	}
	return out
}

// @ID openflare_waf_list
// @Summary List WAF flows or inspect one flow and site bindings
// @Description Discover existing WAF flows by name and ID. Supply site_id to inspect a site's ordered flow IDs, or flow_id to return detailed flow metadata without raw visual graph payloads.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param site_id query string false "Optional site record ID from openflare_site_list"
// @Param flow_id query string false "Optional WAF flow ID for detailed metadata and site bindings"
// @Success 200 {object} OperationResponse{data=WAFFlowList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"waf list","scope":"security:read","effect":"read","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"},"flow_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/waf/flows [get]
func listWAFFlows(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	result := WAFFlowList{Results: make([]WAFFlow, 0), BoundFlowIDs: make([]string, 0)}
	if sitePtr, err := optionalRecordID(input, "site_id"); err != nil {
		return nil, invalidArguments(err)
	} else if sitePtr != nil {
		if _, err = cpsite.GetProxyRouteByID(ctx, *sitePtr); err != nil {
			return nil, resourceFailure(ctx, "list site WAF flows", err)
		}
		ids, err := waf.ListSiteRuleGroupIDs(ctx, *sitePtr)
		if err != nil {
			return nil, resourceFailure(ctx, "list site WAF flows", err)
		}
		result.BoundFlowIDs = boundFlowIDStrings(ids)
	}
	if flowPtr, err := optionalRecordID(input, "flow_id"); err != nil {
		return nil, invalidArguments(err)
	} else if flowPtr != nil {
		view, err := waf.GetRule(ctx, *flowPtr)
		if err != nil {
			return nil, resourceFailure(ctx, "get WAF flow", err)
		}
		detail := summarizeWAFRule(view)
		result.Detail = &detail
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

// @ID openflare_site_set_waf
// @Summary Bind, unbind, or replace WAF flows on a website
// @Description Supply flow_ids to replace a website's ordered non-global WAF flow bindings atomically, or supply add_flow_id or remove_flow_id to adjust a single binding. Enabled global flows apply independently.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param site_id path string true "Site record ID from openflare_site_list"
// @Param body body SiteSetWAFBody true "WAF binding change (provide exactly one of flow_ids, add_flow_id, or remove_flow_id)"
// @Success 200 {object} OperationResponse{data=SiteWAFFlowsResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"site set-waf","scope":"security:write","effect":"write","parameters":{"site_id":{"pattern":"^[1-9][0-9]{0,18}$"},"flow_ids":{"minItems":0,"maxItems":100}}}
// @Router /api/v1/automation/sites/{site_id}/waf [patch]
func setSiteWAF(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	siteID, err := recordID(input, "site_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body SiteSetWAFBody
	if err := decodeBodyFields("openflare_site_set_waf", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	modes := 0
	if body.FlowIDs != nil {
		modes++
	}
	if body.AddFlowID != "" {
		modes++
	}
	if body.RemoveFlowID != "" {
		modes++
	}
	if modes != 1 {
		return nil, invalidArguments(errors.New("provide exactly one of flow_ids, add_flow_id, or remove_flow_id"))
	}
	if body.FlowIDs != nil {
		flowIDs, err := parseRecordIDList(*body.FlowIDs, "flow_ids must contain positive decimal WAF flow IDs")
		if err != nil {
			return nil, invalidArguments(err)
		}
		res, err := waf.ReplaceSiteRuleGroups(ctx, siteID, flowIDs)
		if err != nil {
			return nil, resourceFailure(ctx, "replace site WAF flows", err)
		}
		return SiteWAFFlowsResult{SiteID: decimalID(siteID), BoundFlowIDs: boundFlowIDStrings(res.AppliedIDs), State: savedState}, nil
	}
	return toggleSingleSiteWAF(ctx, siteID, body)
}

func toggleSingleSiteWAF(ctx context.Context, siteID uint, body SiteSetWAFBody) (any, *operationError) {
	rawFlowID := body.RemoveFlowID
	bind := body.AddFlowID != ""
	if bind {
		rawFlowID = body.AddFlowID
	}
	flowID, err := parseBodyID(rawFlowID, "flow_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	err = cpsecurity.SetWAFSiteRuleGroup(ctx, siteID, flowID, bind)
	if errors.Is(err, cpsecurity.ErrWAFGroupGlobal) {
		return nil, &operationError{http.StatusConflict, "GLOBAL_WAF_FLOW", err.Error()}
	}
	if err != nil {
		return nil, resourceFailure(ctx, "set site WAF flow", err)
	}
	ids, err := waf.ListSiteRuleGroupIDs(ctx, siteID)
	if err != nil {
		return nil, resourceFailure(ctx, "list site WAF flows", err)
	}
	return SiteWAFFlowsResult{SiteID: decimalID(siteID), BoundFlowIDs: boundFlowIDStrings(ids), State: savedState}, nil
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

// @ID openflare_attack_group_save
// @Summary Create or update an attack protection rule group
// @Description Create an attack protection group, or supply group_id to update an existing group used in WAF security check nodes. Omitted categories are disabled; block_threshold (1-1000, default 70) is preserved on update when omitted; omit rule_overrides to preserve existing per-rule settings or pass {} to clear them.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body AttackGroupSaveBody true "Attack protection group settings"
// @Success 200 {object} OperationResponse{data=AttackGroupSaved}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"attack-group save","scope":"security:write","effect":"write"}
// @Router /api/v1/automation/waf/attack-groups [post]
func saveAttackGroup(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body AttackGroupSaveBody
	if err := decodeBodyFields("openflare_attack_group_save", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	var id uint
	if body.GroupID != "" {
		parsed, err := parseBodyID(body.GroupID, paramGroupID)
		if err != nil {
			return nil, invalidArguments(err)
		}
		id = parsed
	}
	item, err := waf.SaveAttackGroup(ctx, id, waf.AttackGroupInput{
		Name: body.Name, Levels: body.Levels, RuleOverrides: body.RuleOverrides, BlockThreshold: body.BlockThreshold,
	})
	if err != nil {
		var validation *waf.RuleValidationError
		if errors.As(err, &validation) {
			return nil, invalidArguments(validation)
		}
		return nil, resourceFailure(ctx, "save attack protection group", err)
	}
	return AttackGroupSaved{Group: summarizeAttackGroup(*item), State: savedState}, nil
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

// @ID openflare_whitelist_save
// @Summary Create or update a global WAF request whitelist rule
// @Description Create a host and path exemption rule, or supply entry_id to replace an existing global WAF whitelist rule.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body WhitelistSaveBody true "Whitelist rule"
// @Success 200 {object} OperationResponse{data=WhitelistWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"whitelist save","scope":"security:write","effect":"write"}
// @Router /api/v1/automation/waf/whitelist [post]
func saveWhitelist(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body WhitelistSaveBody
	if err := decodeBodyFields("openflare_whitelist_save", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	var id uint
	if body.EntryID != "" {
		parsed, err := parseBodyID(body.EntryID, "entry_id")
		if err != nil {
			return nil, invalidArguments(err)
		}
		id = parsed
	}
	entry, err := waf.SaveWhitelistEntry(ctx, id, waf.WhitelistEntryInput{
		Domain: body.Domain, PathMatch: body.PathMatch, Path: body.Path,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "save WAF whitelist entry", err)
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

var sensitiveHTTPHeaderLine = regexp.MustCompile(`(?im)^(authorization|cookie|set-cookie|proxy-authorization|x-api-key|x-access-token):.*$`)

func fetchAttackRequestPreview(ctx context.Context, input map[string]string) (any, *operationError) {
	id, err := strconv.ParseUint(input["log_id"], 10, 64)
	if err != nil || id == 0 {
		return nil, invalidArguments(errors.New("log_id must be a positive decimal record ID when view is request"))
	}
	nodeID := strings.TrimSpace(input["node_id"])
	if nodeID == "" {
		return nil, invalidArguments(errors.New("node_id is required when view is request"))
	}
	ts, err := time.Parse(time.RFC3339, input["logged_at"])
	if err != nil || ts.Unix() < 1 {
		return nil, invalidArguments(errors.New("logged_at must be an RFC3339 timestamp when view is request"))
	}
	res, err := waf.GetAttackLogRequest(ctx, id, waf.AttackLogRequestQuery{NodeID: nodeID, LoggedAt: ts.Unix()})
	if err != nil {
		return nil, operationFailed(ctx, "get attack log request", err)
	}
	if res == nil || res.Request == nil {
		return nil, &operationError{http.StatusNotFound, errCodeNotFound, "Attack log request preview was not found."}
	}
	copied := *res.Request
	if copied.Message != "" {
		copied.Message = sensitiveHTTPHeaderLine.ReplaceAllString(copied.Message, "$1: [REDACTED]")
	}
	return WAFAttackLogsOutput{View: "request", Request: &copied}, nil
}

const attackLogViewLogs = "logs"

// @ID openflare_waf_attack_logs
// @Summary Query WAF attack events, logs, or request preview
// @Description Read aggregated WAF attack events (view=events), individual inspection logs (view=logs), or the redacted captured HTTP request preview for one log record (view=request with log_id, node_id, and logged_at).
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param view query string false "Result view: events, logs, or request" Enums(events,logs,request) default(events)
// @Param page query integer false "Zero-based page index" minimum(0) maximum(1000000) default(0)
// @Param page_size query integer false "Records per page" minimum(1) maximum(100) default(25)
// @Param remote_addr query string false "Source IP filter" maxlength(128)
// @Param host query string false "Hostname filter" maxlength(253)
// @Param node_id query string false "Node registration ID filter (required when view=request)" maxlength(64)
// @Param action query string false "Filter by WAF action (all, blocked, observed)" Enums(all,blocked,observed)
// @Param since query string false "Inclusive RFC3339 start timestamp" maxlength(35)
// @Param until query string false "Exclusive RFC3339 end timestamp" maxlength(35)
// @Param exact query boolean false "Match exact host and source IP" default(false)
// @Param log_id query string false "Attack log record ID (required when view=request)" maxlength(20)
// @Param logged_at query string false "RFC3339 timestamp from logs view (required when view=request)" maxlength(35)
// @Success 200 {object} OperationResponse{data=WAFAttackLogsOutput}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"waf attack-logs","scope":"security:read","effect":"read"}
// @Router /api/v1/automation/waf/attack-logs [get]
func queryWAFAttackLogs(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	view := input["view"]
	if view == "" {
		view = "events"
	}
	if view == "request" {
		return fetchAttackRequestPreview(ctx, input)
	}
	defaultAction := "blocked"
	if view == attackLogViewLogs {
		defaultAction = "all"
	}
	filter, err := buildAttackFilter(input, defaultAction)
	if err != nil {
		return nil, invalidArguments(err)
	}
	if view == attackLogViewLogs {
		res, err := waf.ListAttackLogs(ctx, filter)
		if err != nil {
			return nil, operationFailed(ctx, "list attack logs", err)
		}
		return WAFAttackLogsOutput{View: attackLogViewLogs, Total: res.Total, Logs: res.Results}, nil
	}
	res, err := waf.ListAttackEvents(ctx, filter)
	if err != nil {
		return nil, operationFailed(ctx, "list attack events", err)
	}
	return WAFAttackLogsOutput{View: "events", Total: res.Total, Events: res.Results}, nil
}
