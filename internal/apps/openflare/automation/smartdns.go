// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/smartdns"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
)

const (
	smartDNSActionQuarantine   = "quarantine"
	smartDNSActionUpdateBinary = "update_binary"
)

// SmartDNSOverview aliases smartdns.OverviewResult for Swagger documentation resolution.
type SmartDNSOverview = smartdns.OverviewResult

// SmartDNSInstanceUpdateResult aliases cpdns.InstanceUpdateResult for Swagger documentation resolution.
type SmartDNSInstanceUpdateResult = cpdns.InstanceUpdateResult

// SmartDNSPolicyConfig aliases cpdns.PolicyConfig for Swagger documentation resolution.
type SmartDNSPolicyConfig = cpdns.PolicyConfig

// SmartDNSPolicyDetail aliases cpdns.PolicyView for Swagger documentation resolution.
type SmartDNSPolicyDetail = cpdns.PolicyView

// SmartDNSInstanceSafe exposes SmartDNS worker instance metadata without access tokens or install commands.
type SmartDNSInstanceSafe struct {
	ID                    uint       `json:"id"`
	InstanceID            string     `json:"instance_id"`
	Name                  string     `json:"name"`
	Mode                  string     `json:"mode"`
	PublicAddr            string     `json:"public_addr"`
	ListenAddr            string     `json:"listen_addr"`
	GeoName               string     `json:"geo_name"`
	GeoLatitude           *float64   `json:"geo_latitude,omitempty"`
	GeoLongitude          *float64   `json:"geo_longitude,omitempty"`
	Version               string     `json:"version"`
	Status                string     `json:"status"`
	Connected             bool       `json:"connected"`
	SnapshotVersion       uint64     `json:"snapshot_version"`
	SnapshotETag          string     `json:"snapshot_etag"`
	QPS                   float64    `json:"qps"`
	P50Ms                 float64    `json:"p50_ms"`
	P95Ms                 float64    `json:"p95_ms"`
	P99Ms                 float64    `json:"p99_ms"`
	SuccessTotal          uint64     `json:"success_total"`
	ErrorTotal            uint64     `json:"error_total"`
	CacheHitRatio         float64    `json:"cache_hit_ratio"`
	CPUUsagePercent       float64    `json:"cpu_usage_percent"`
	MemoryUsagePercent    float64    `json:"memory_usage_percent"`
	RemoteUpdateSupported bool       `json:"remote_update_supported"`
	UpdateChannel         string     `json:"update_channel"`
	UpdateStatus          string     `json:"update_status"`
	UpdateRequestedAt     *time.Time `json:"update_requested_at,omitempty"`
	LastSeenAt            *time.Time `json:"last_seen_at,omitempty"`
	LastError             string     `json:"last_error"`
	QuarantinedAt         *time.Time `json:"quarantined_at,omitempty"`
	QuarantineReason      string     `json:"quarantine_reason"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// SmartDNSInstanceList wraps registered SmartDNS instances.
type SmartDNSInstanceList struct {
	Results []SmartDNSInstanceSafe `json:"results"`
}

// SmartDNSPolicySummary exposes SmartDNS policy configuration and compiled JDM without recursive graph payloads.
type SmartDNSPolicySummary struct {
	ID               uint     `json:"id"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	ScopeType        string   `json:"scope_type"`
	ScopeDomains     []string `json:"scope_domains"`
	StrategyType     string   `json:"strategy_type"`
	Priority         int      `json:"priority"`
	TTL              int      `json:"ttl"`
	MaxAnswers       int      `json:"max_answers"`
	Enabled          bool     `json:"enabled"`
	IsDefault        bool     `json:"is_default"`
	FallbackStrategy string   `json:"fallback_strategy"`
	FallbackNodeIDs  []string `json:"fallback_node_ids"`
	Mode             string   `json:"mode"`
	LatencyWeight    float64  `json:"latency_weight"`
	LoadWeight       float64  `json:"load_weight"`
	GeoWeight        float64  `json:"geo_weight"`
	UseTagWeights    bool     `json:"use_tag_weights"`
	NodeIDs          []string `json:"node_ids,omitempty"`
	Countries        []string `json:"countries,omitempty"`
	Tags             []string `json:"tags,omitempty"`
	HasGraph         bool     `json:"has_graph"`
	CNAMETargets     []string `json:"cname_targets,omitempty"`
	JDMJSON          string   `json:"jdm_json"`
	Revision         int      `json:"revision"`
}

// SmartDNSPolicyList wraps configured SmartDNS policies and optional single-policy detail.
type SmartDNSPolicyList struct {
	Results []SmartDNSPolicySummary `json:"results"`
	Detail  *SmartDNSPolicyDetail   `json:"detail,omitempty"`
}

// SmartDNSPolicySaveBody defines create, update, or dry-run validation fields for a SmartDNS routing policy.
type SmartDNSPolicySaveBody struct {
	// Optional decimal policy ID; omit to create or supply to replace an existing policy.
	PolicyID string `json:"policy_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Validate, compile, and check CNAME route conflicts without persisting changes.
	DryRun bool `json:"dry_run,omitempty"`
	// Policy display name (1 to 128 characters).
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Optional policy description.
	Description string `json:"description,omitempty" maxLength:"255"`
	// Domain scope mode: all (default) or domains.
	ScopeType string `json:"scope_type,omitempty" enums:"all,domains"`
	// Exact or wildcard hostnames matched when scope_type is domains.
	ScopeDomains []string `json:"scope_domains,omitempty"`
	// Scheduling strategy: smart (default), load_balance, or custom.
	StrategyType string `json:"strategy_type,omitempty" enums:"smart,load_balance,custom"`
	// Evaluation priority (lower values evaluate earlier; 0 defaults to 100).
	Priority int `json:"priority,omitempty" minimum:"0" maximum:"1000000"`
	// Default answer TTL in seconds (10 to 86400; omit for 60).
	TTL int `json:"ttl,omitempty" minimum:"10" maximum:"86400"`
	// Maximum A/AAAA records per response (1 to 16; omit for 1).
	MaxAnswers int `json:"max_answers,omitempty" minimum:"1" maximum:"16"`
	// Whether the policy is active (defaults to true on create; preserved on update when omitted).
	Enabled *bool `json:"enabled,omitempty"`
	// Promote as the sole enabled default policy (defaults to false on create; preserved on update when omitted).
	IsDefault *bool `json:"is_default,omitempty"`
	// Fallback strategy when primary candidates are empty: smart (default), load_balance, static_nodes, or all_healthy.
	FallbackStrategy string `json:"fallback_strategy,omitempty" enums:"smart,load_balance,static_nodes,all_healthy"`
	// Edge node registration IDs used when fallback_strategy is static_nodes.
	FallbackNodeIDs []string `json:"fallback_node_ids,omitempty"`
	// Structured scoring weights, filters/exclusions, and optional flow graph (config.graph takes precedence over jdm_json).
	Config *SmartDNSPolicyConfig `json:"config,omitempty"`
	// Raw zen-engine JDM JSON when customizing rules directly without config.graph.
	JDMJSON string `json:"jdm_json,omitempty" maxLength:"100000"`
}

// SmartDNSPolicySaveResult confirms a saved or dry-run validated SmartDNS routing policy.
type SmartDNSPolicySaveResult struct {
	Policy       *SmartDNSPolicyDetail `json:"policy,omitempty"`
	CompiledJDM  string                `json:"compiled_jdm,omitempty"`
	CNAMETargets []string              `json:"cname_targets,omitempty"`
	State        string                `json:"state"`
}

// SmartDNSResourceState confirms state updates on a SmartDNS record.
type SmartDNSResourceState struct {
	TargetID string `json:"target_id"`
	State    string `json:"state"`
}

// SmartDNSSimulateSummary summarizes an offline/debug SmartDNS resolution simulation.
type SmartDNSSimulateSummary struct {
	Domain    string                          `json:"domain"`
	QType     string                          `json:"qtype"`
	Client    smartdns.SimulatorClientContext `json:"client"`
	Selection cpdns.SelectionResult           `json:"selection"`
}

// SmartDNSInstanceControlBody quarantines one instance or triggers binary updates on selected instances.
type SmartDNSInstanceControlBody struct {
	// Control action: quarantine (requires instance_record_id) or update_binary (requires instance_ids).
	Action string `json:"action" binding:"required" enums:"quarantine,update_binary"`
	// Decimal SmartDNS instance record ID when action is quarantine.
	InstanceRecordID string `json:"instance_record_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Operator-visible isolation reason when action is quarantine.
	Reason string `json:"reason,omitempty" maxLength:"255"`
	// Decimal instance record IDs when action is update_binary.
	InstanceIDs []string `json:"instance_ids,omitempty"`
	// Target release channel when action is update_binary: stable or canary.
	Channel string `json:"channel,omitempty" enums:"stable,canary"`
}

// SmartDNSInstanceControlResult reports the outcome of a SmartDNS instance control action.
type SmartDNSInstanceControlResult struct {
	Instance *SmartDNSInstanceSafe         `json:"instance,omitempty"`
	Update   *SmartDNSInstanceUpdateResult `json:"update,omitempty"`
	State    string                        `json:"state"`
}

func registerSmartDNSBindings(handlers map[string]operationFunc) {
	handlers["openflare_smartdns_overview"] = getSmartDNSOverview
	handlers["openflare_smartdns_simulate"] = simulateSmartDNS
	handlers["openflare_smartdns_instance_list"] = listSmartDNSInstances
	handlers["openflare_smartdns_instance_control"] = controlSmartDNSInstances
	handlers["openflare_smartdns_policy_list"] = listSmartDNSPolicies
	handlers["openflare_smartdns_policy_save"] = saveSmartDNSPolicy
	handlers["openflare_smartdns_policy_delete"] = deleteSmartDNSPolicy
	handlers["openflare_smartdns_policy_set_default"] = setDefaultSmartDNSPolicy
}

func summarizeSmartDNSInstance(v cpdns.InstanceView) SmartDNSInstanceSafe {
	return SmartDNSInstanceSafe{
		ID: v.ID, InstanceID: v.InstanceID, Name: v.Name, Mode: v.Mode,
		PublicAddr: v.PublicAddr, ListenAddr: v.ListenAddr, GeoName: v.GeoName,
		GeoLatitude: v.GeoLatitude, GeoLongitude: v.GeoLongitude,
		Version: v.Version, Status: v.Status, Connected: v.Connected,
		SnapshotVersion: v.SnapshotVersion, SnapshotETag: v.SnapshotETag,
		QPS: v.QPS, P50Ms: v.P50Ms, P95Ms: v.P95Ms, P99Ms: v.P99Ms,
		SuccessTotal: v.SuccessTotal, ErrorTotal: v.ErrorTotal,
		CacheHitRatio: v.CacheHitRatio, CPUUsagePercent: v.CPUUsagePercent,
		MemoryUsagePercent:    v.MemoryUsagePercent,
		RemoteUpdateSupported: v.RemoteUpdateSupported,
		UpdateChannel:         v.UpdateChannel, UpdateStatus: v.UpdateStatus,
		UpdateRequestedAt: v.UpdateRequestedAt, LastSeenAt: v.LastSeenAt,
		LastError: v.LastError, QuarantinedAt: v.QuarantinedAt,
		QuarantineReason: v.QuarantineReason, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}

func summarizeSmartDNSPolicy(p *cpdns.PolicyView) SmartDNSPolicySummary {
	if p == nil {
		return SmartDNSPolicySummary{}
	}
	return SmartDNSPolicySummary{
		ID:               p.ID,
		Name:             p.Name,
		Description:      p.Description,
		ScopeType:        p.ScopeType,
		ScopeDomains:     p.ScopeDomains,
		StrategyType:     p.StrategyType,
		Priority:         p.Priority,
		TTL:              p.TTL,
		MaxAnswers:       p.MaxAnswers,
		Enabled:          p.Enabled,
		IsDefault:        p.IsDefault,
		FallbackStrategy: p.FallbackStrategy,
		FallbackNodeIDs:  p.FallbackNodeIDs,
		Mode:             p.Config.Mode,
		LatencyWeight:    p.Config.Weights.Latency,
		LoadWeight:       p.Config.Weights.Load,
		GeoWeight:        p.Config.Weights.Geo,
		UseTagWeights:    p.Config.UseTagWeights,
		NodeIDs:          p.Config.Filters.NodeIDs,
		Countries:        p.Config.Filters.Countries,
		Tags:             p.Config.Filters.Tags,
		HasGraph:         p.Config.Graph != nil,
		CNAMETargets:     p.CNAMETargets,
		JDMJSON:          p.JDMJSON,
		Revision:         p.Revision,
	}
}

// @ID openflare_smartdns_overview
// @Summary Get SmartDNS cluster overview
// @Description Return instance online totals, QPS, latency percentiles, cache hit ratios, and time-series data.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param instance_id query string false "Filter timeseries by SmartDNS instance public ID" maxlength(128)
// @Param window query string false "Time window: 1h, 6h, 24h, or 7d" Enums(1h,6h,24h,7d) default(24h)
// @Success 200 {object} OperationResponse{data=SmartDNSOverview}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"smartdns overview","scope":"dns:read","effect":"read"}
// @Router /api/v1/automation/smartdns/overview [get]
func getSmartDNSOverview(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	res, err := smartdns.GetOverview(ctx, strings.TrimSpace(input["instance_id"]), strings.TrimSpace(input["window"]))
	if err != nil {
		return nil, resourceFailure(ctx, "smartdns overview", err)
	}
	return res, nil
}

// @ID openflare_smartdns_simulate
// @Summary Simulate SmartDNS routing resolution
// @Description Delegate SmartDNS Geo/ASN detection, policy branches, and 4-stage node scoring to an online openflare-dns instance.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param domain query string true "Target hostname to simulate" minlength(1) maxlength(253)
// @Param qtype query string false "DNS record type: A, AAAA or CNAME (defaults to A)" Enums(A,AAAA,CNAME) default(A)
// @Param client_ip query string true "Simulated client IPv4 or IPv6 address" minlength(1) maxlength(64)
// @Param policy_id query string false "Optional explicit decimal policy_id to test against"
// @Param at_unix query integer false "Simulation time as Unix seconds" minimum(0)
// @Param has_ecs query boolean false "Simulate EDNS Client Subnet presence"
// @Success 200 {object} OperationResponse{data=SmartDNSSimulateSummary}
// @Failure 400,401,403,404,500,502,503 {object} OperationResponse
// @x-automation {"cli":"smartdns simulate","scope":"dns:read","effect":"read","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/simulate [get]
func simulateSmartDNS(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	policyID, err := optionalRecordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var hasECS *bool
	if rawECS := strings.TrimSpace(input["has_ecs"]); rawECS != "" {
		parsedECS, err := strconv.ParseBool(rawECS)
		if err != nil {
			return nil, invalidArguments(errors.New("has_ecs must be a boolean"))
		}
		hasECS = &parsedECS
	}
	var at *uint64
	if raw := strings.TrimSpace(input["at_unix"]); raw != "" {
		value, parseErr := strconv.ParseUint(raw, 10, 64)
		if parseErr != nil {
			return nil, invalidArguments(errors.New("at_unix must be Unix seconds"))
		}
		at = &value
	}
	res, err := smartdns.SimulateResolution(ctx, smartdns.SimulateInput{
		AtUnix:   at,
		Domain:   input["domain"],
		QType:    input["qtype"],
		ClientIP: input["client_ip"],
		PolicyID: policyID,
		HasECS:   hasECS,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "simulate smartdns", err)
	}
	return SmartDNSSimulateSummary{
		Domain:    res.Domain,
		QType:     res.QType,
		Client:    res.Client,
		Selection: res.Selection,
	}, nil
}

// @ID openflare_smartdns_instance_list
// @Summary List SmartDNS worker instances
// @Description List registered SmartDNS instances without exposing worker access tokens.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=SmartDNSInstanceList}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"smartdns instances","scope":"dns:read","effect":"read"}
// @Router /api/v1/automation/smartdns/instances [get]
func listSmartDNSInstances(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	items, err := cpdns.ListInstances(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list smartdns instances", err)
	}
	results := make([]SmartDNSInstanceSafe, 0, len(items))
	for _, item := range items {
		results = append(results, summarizeSmartDNSInstance(item))
	}
	return SmartDNSInstanceList{Results: results}, nil
}

// @ID openflare_smartdns_instance_control
// @Summary Quarantine a SmartDNS instance or trigger binary updates
// @Description Execute quarantine on one SmartDNS instance (instance_record_id) or queue binary self-updates on selected standalone instances (instance_ids).
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body SmartDNSInstanceControlBody true "Instance control action and target parameters"
// @Success 200 {object} OperationResponse{data=SmartDNSInstanceControlResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns instance-control","scope":"dns:write","effect":"write"}
// @Router /api/v1/automation/smartdns/instances/control [post]
func controlSmartDNSInstances(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body SmartDNSInstanceControlBody
	if err := decodeBodyFields("openflare_smartdns_instance_control", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	switch body.Action {
	case smartDNSActionQuarantine:
		if body.InstanceRecordID == "" {
			return nil, invalidArguments(errors.New("instance_record_id is required for quarantine"))
		}
		id, err := parseBodyID(body.InstanceRecordID, "instance_record_id")
		if err != nil {
			return nil, invalidArguments(err)
		}
		view, err := cpdns.QuarantineInstance(ctx, id, body.Reason)
		if err != nil {
			return nil, resourceFailure(ctx, "quarantine smartdns instance", err)
		}
		summary := summarizeSmartDNSInstance(*view)
		return SmartDNSInstanceControlResult{Instance: &summary, State: "quarantined"}, nil
	case smartDNSActionUpdateBinary:
		if len(body.InstanceIDs) == 0 {
			return nil, invalidArguments(errors.New("instance_ids is required for update_binary"))
		}
		ids, err := parseRecordIDList(body.InstanceIDs, "instance_ids must contain positive decimal instance record IDs")
		if err != nil {
			return nil, invalidArguments(err)
		}
		res, err := cpdns.RequestInstanceUpdates(ctx, cpdns.InstanceUpdateInput{
			InstanceIDs: ids,
			Channel:     strings.TrimSpace(body.Channel),
		})
		if err != nil {
			return nil, resourceFailure(ctx, "request smartdns instance updates", err)
		}
		return SmartDNSInstanceControlResult{Update: res, State: "update_requested"}, nil
	default:
		return nil, invalidArguments(errors.New("action must be quarantine or update_binary"))
	}
}

// @ID openflare_smartdns_policy_list
// @Summary List SmartDNS routing policies or inspect one policy
// @Description List all configured SmartDNS routing policies in priority order, or pass policy_id to include full detail (config with flow graph/exclusions, cname_targets, and compiled JDM model).
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param policy_id query string false "Optional decimal SmartDNS policy ID"
// @Success 200 {object} OperationResponse{data=SmartDNSPolicyList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"smartdns policies","scope":"dns:read","effect":"read","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/policies [get]
func listSmartDNSPolicies(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	policyPtr, err := optionalRecordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if policyPtr != nil {
		item, err := cpdns.GetPolicy(ctx, *policyPtr)
		if err != nil {
			return nil, resourceFailure(ctx, "get smartdns policy", err)
		}
		normalizePolicyConfigSlices(&item.Config)
		return SmartDNSPolicyList{
			Results: []SmartDNSPolicySummary{summarizeSmartDNSPolicy(item)},
			Detail:  item,
		}, nil
	}
	items, err := cpdns.ListPolicies(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list smartdns policies", err)
	}
	results := make([]SmartDNSPolicySummary, 0, len(items))
	for i := range items {
		results = append(results, summarizeSmartDNSPolicy(&items[i]))
	}
	return SmartDNSPolicyList{Results: results}, nil
}

// @ID openflare_smartdns_policy_save
// @Summary Create, update, or validate a SmartDNS routing policy
// @Description Create a preset or custom SmartDNS policy (flow graph in config.graph or raw jdm_json), supply policy_id to replace an existing policy, or set dry_run=true to validate and compile without persisting. Enabling a policy with CNAME targets requires all non-quarantined openflare-dns instances to be connected and CNAME-capable.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body SmartDNSPolicySaveBody true "SmartDNS routing policy definition"
// @Success 200 {object} OperationResponse{data=SmartDNSPolicySaveResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns policy-save","scope":"dns:write","effect":"write","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"},"scope_domains":{"minItems":0,"maxItems":256},"fallback_node_ids":{"minItems":0,"maxItems":256}}}
// @Router /api/v1/automation/smartdns/policies [post]
func saveSmartDNSPolicy(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body SmartDNSPolicySaveBody
	if err := decodeBodyFields("openflare_smartdns_policy_save", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	var id uint
	if body.PolicyID != "" {
		parsed, err := parseBodyID(body.PolicyID, "policy_id")
		if err != nil {
			return nil, invalidArguments(err)
		}
		id = parsed
	}
	req := cpdns.PolicyInput{
		Name:             body.Name,
		Description:      body.Description,
		ScopeType:        body.ScopeType,
		ScopeDomains:     body.ScopeDomains,
		StrategyType:     body.StrategyType,
		Priority:         body.Priority,
		TTL:              body.TTL,
		MaxAnswers:       body.MaxAnswers,
		Enabled:          body.Enabled,
		IsDefault:        body.IsDefault,
		FallbackStrategy: body.FallbackStrategy,
		FallbackNodeIDs:  body.FallbackNodeIDs,
		JDMJSON:          body.JDMJSON,
	}
	if body.Config != nil {
		req.Config = *body.Config
	}
	if body.DryRun {
		res, err := cpdns.PreviewPolicy(ctx, id, req, smartdns.CheckPolicyAliasRoutes)
		if err != nil {
			return nil, resourceFailure(ctx, "validate smartdns policy", err)
		}
		return SmartDNSPolicySaveResult{
			CompiledJDM:  res.CompiledJDM,
			CNAMETargets: cpdns.AliasTargets(res.CompiledJDM),
			State:        "validated",
		}, nil
	}
	var (
		saved *cpdns.PolicyView
		err   error
	)
	if id > 0 {
		saved, err = cpdns.UpdatePolicy(ctx, id, req, smartdns.CheckAliasPublication)
	} else {
		saved, err = cpdns.CreatePolicy(ctx, req, smartdns.CheckAliasPublication)
	}
	if err != nil {
		return nil, resourceFailure(ctx, "save smartdns policy", err)
	}
	normalizePolicyConfigSlices(&saved.Config)
	return SmartDNSPolicySaveResult{
		Policy:       saved,
		CompiledJDM:  saved.JDMJSON,
		CNAMETargets: saved.CNAMETargets,
		State:        savedState,
	}, nil
}

// normalizePolicyConfigSlices replaces nil filter slices with empty slices so returned
// policy configs round-trip cleanly against the closed JSON array schema in policy_save.
func normalizePolicyConfigSlices(cfg *cpdns.PolicyConfig) {
	if cfg == nil {
		return
	}
	normalizePolicyFilters(&cfg.Filters)
	if cfg.Graph == nil {
		return
	}
	for i := range cfg.Graph.Nodes {
		data := &cfg.Graph.Nodes[i].Data
		normalizePolicyFilters(data.Filters)
		if data.Backup != nil {
			normalizePolicyFilters(&data.Backup.Filters)
		}
	}
}

func normalizePolicyFilters(filters *cpdns.PolicyFilters) {
	if filters == nil {
		return
	}
	if filters.NodeIDs == nil {
		filters.NodeIDs = []string{}
	}
	if filters.Countries == nil {
		filters.Countries = []string{}
	}
	if filters.Tags == nil {
		filters.Tags = []string{}
	}
	if filters.Exclude != nil {
		if filters.Exclude.NodeIDs == nil {
			filters.Exclude.NodeIDs = []string{}
		}
		if filters.Exclude.Countries == nil {
			filters.Exclude.Countries = []string{}
		}
		if filters.Exclude.Tags == nil {
			filters.Exclude.Tags = []string{}
		}
	}
}

// @ID openflare_smartdns_policy_delete
// @Summary Delete a custom SmartDNS routing policy
// @Description Delete a non-default SmartDNS policy not referenced by any Cloudflare SmartDNS pointing group.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param policy_id path string true "Decimal SmartDNS policy ID"
// @Success 200 {object} OperationResponse{data=SmartDNSResourceState}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns policy-delete","scope":"dns:write","effect":"write","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/policies/{policy_id} [delete]
func deleteSmartDNSPolicy(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := cpdns.DeletePolicy(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete smartdns policy", err)
	}
	return SmartDNSResourceState{TargetID: decimalID(id), State: stateDeleted}, nil
}

// @ID openflare_smartdns_policy_set_default
// @Summary Set default SmartDNS routing policy
// @Description Promote a SmartDNS routing policy as the cluster default policy.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param policy_id path string true "Decimal SmartDNS policy ID"
// @Success 200 {object} OperationResponse{data=SmartDNSResourceState}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns policy-default","scope":"dns:write","effect":"write","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/policies/{policy_id}/default [post]
func setDefaultSmartDNSPolicy(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := cpdns.SetDefaultPolicy(ctx, id, smartdns.CheckAliasPublication); err != nil {
		return nil, resourceFailure(ctx, "set default smartdns policy", err)
	}
	return SmartDNSResourceState{TargetID: decimalID(id), State: "default"}, nil
}
