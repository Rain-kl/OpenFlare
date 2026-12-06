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

// SmartDNSOverview aliases smartdns.OverviewResult for Swagger documentation resolution.
type SmartDNSOverview = smartdns.OverviewResult

// SmartDNSDelegationVerify aliases smartdns.DelegationVerifyResult for Swagger documentation resolution.
type SmartDNSDelegationVerify = smartdns.DelegationVerifyResult

// SmartDNSDelegationApply aliases smartdns.DelegationApplyResult for Swagger documentation resolution.
type SmartDNSDelegationApply = smartdns.DelegationApplyResult

// SmartDNSInstanceUpdateResult aliases cpdns.InstanceUpdateResult for Swagger documentation resolution.
type SmartDNSInstanceUpdateResult = cpdns.InstanceUpdateResult

// SmartDNSPolicyValidateResult aliases cpdns.PolicyValidateResult for Swagger documentation resolution.
type SmartDNSPolicyValidateResult = cpdns.PolicyValidateResult

// SmartDNSSettingsSafe exposes SmartDNS control-plane settings without discovery tokens.
type SmartDNSSettingsSafe struct {
	Enabled                 bool     `json:"enabled"`
	DelegationDomain        string   `json:"delegation_domain"`
	NSHosts                 []string `json:"ns_hosts"`
	DefaultTTL              int      `json:"default_ttl"`
	SnapshotIntervalSeconds int      `json:"snapshot_interval_seconds"`
	UpdateRepo              string   `json:"update_repo"`
}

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

// SmartDNSInstanceWriteResult confirms creation or state updates of a SmartDNS instance.
type SmartDNSInstanceWriteResult struct {
	Instance SmartDNSInstanceSafe `json:"instance"`
	State    string               `json:"state"`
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
	JDMJSON          string   `json:"jdm_json"`
	Revision         int      `json:"revision"`
}

// SmartDNSPolicyList wraps configured SmartDNS policies.
type SmartDNSPolicyList struct {
	Results []SmartDNSPolicySummary `json:"results"`
}

// SmartDNSPolicyWriteResult confirms a saved SmartDNS policy.
type SmartDNSPolicyWriteResult struct {
	Policy SmartDNSPolicySummary `json:"policy"`
	State  string                `json:"state"`
}

// SmartDNSResourceState confirms deletion or state updates on a SmartDNS record.
type SmartDNSResourceState struct {
	TargetID string `json:"target_id"`
	State    string `json:"state"`
}

// SmartDNSSimulateSummary summarizes an offline/debug SmartDNS resolution simulation.
type SmartDNSSimulateSummary struct {
	Domain    string                       `json:"domain"`
	QType     string                       `json:"qtype"`
	Client    smartdns.SimulatorClientContext `json:"client"`
	Selection cpdns.SelectionResult        `json:"selection"`
}

// SmartDNSSettingsBody updates global SmartDNS settings.
type SmartDNSSettingsBody struct {
	// Enable or disable SmartDNS routing.
	Enabled *bool `json:"enabled,omitempty"`
	// Primary delegation domain (for example dns.example.com).
	DelegationDomain *string `json:"delegation_domain,omitempty" maxLength:"253"`
	// Authoritative nameserver hostnames advertised by SmartDNS.
	NSHosts []string `json:"ns_hosts,omitempty"`
	// Default DNS record TTL in seconds.
	DefaultTTL *int `json:"default_ttl,omitempty" minimum:"1" maximum:"86400"`
	// Snapshot rebuild interval in seconds.
	SnapshotIntervalSeconds *int `json:"snapshot_interval_seconds,omitempty" minimum:"1"`
	// Optional GitHub owner/repo used for standalone SmartDNS updates.
	UpdateRepo *string `json:"update_repo,omitempty" maxLength:"128"`
}

// SmartDNSDelegationVerifyBody verifies delegation NS records for a domain.
type SmartDNSDelegationVerifyBody struct {
	// Optional domain override; defaults to saved delegation_domain.
	DelegationDomain string `json:"delegation_domain,omitempty" maxLength:"253"`
}

// SmartDNSDelegationApplyBody reconciles NS records for the saved delegation domain.
type SmartDNSDelegationApplyBody struct {
	// Expected saved delegation_domain to confirm concurrency check.
	DelegationDomain string `json:"delegation_domain" binding:"required" minLength:"1" maxLength:"253"`
	// Expected saved ns_hosts list to confirm concurrency check.
	NSHosts []string `json:"ns_hosts" binding:"required"`
}

// SmartDNSInstanceBody creates or updates a standalone SmartDNS worker instance.
type SmartDNSInstanceBody struct {
	// Display name of the SmartDNS worker instance.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Public DNS address advertised to clients.
	PublicAddr string `json:"public_addr" binding:"required" minLength:"1" maxLength:"255"`
	// UDP/TCP DNS listen address (for example :53).
	ListenAddr string `json:"listen_addr,omitempty" maxLength:"128"`
	// Optional geographic location label.
	GeoName string `json:"geo_name,omitempty" maxLength:"128"`
	// Optional decimal latitude coordinate string (for example 35.6762).
	GeoLatitude string `json:"geo_latitude,omitempty" maxLength:"32"`
	// Optional decimal longitude coordinate string (for example 139.6503).
	GeoLongitude string `json:"geo_longitude,omitempty" maxLength:"32"`
}

// SmartDNSInstanceUpdateBody requests binary updates on standalone SmartDNS instances.
type SmartDNSInstanceUpdateBody struct {
	// Decimal instance record IDs to update.
	InstanceIDs []string `json:"instance_ids" binding:"required" minItems:"1"`
	// Target release channel: stable or canary.
	Channel string `json:"channel,omitempty" enums:"stable,canary"`
}

// SmartDNSInstanceQuarantineBody isolates a SmartDNS worker instance.
type SmartDNSInstanceQuarantineBody struct {
	// Operator-visible isolation reason.
	Reason string `json:"reason,omitempty" maxLength:"255"`
}

// SmartDNSPolicyBody defines preset or raw JDM parameters for a SmartDNS routing policy.
type SmartDNSPolicyBody struct {
	// Policy display name.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Optional policy description.
	Description string `json:"description,omitempty" maxLength:"500"`
	// Domain scope mode: global, domain, or wildcard.
	ScopeType string `json:"scope_type" binding:"required" minLength:"1" maxLength:"32"`
	// Hostnames or wildcard patterns matched when scope_type is non-global.
	ScopeDomains []string `json:"scope_domains,omitempty"`
	// Routing strategy preset identifier (for example balanced, latency, geo, static, custom).
	StrategyType string `json:"strategy_type" binding:"required" minLength:"1" maxLength:"32"`
	// Evaluation priority (lower values evaluate earlier).
	Priority int `json:"priority,omitempty"`
	// Response TTL in seconds.
	TTL int `json:"ttl,omitempty" minimum:"0" maximum:"86400"`
	// Maximum DNS answers per response.
	MaxAnswers int `json:"max_answers,omitempty" minimum:"0" maximum:"32"`
	// Enable or disable policy evaluation (defaults to true).
	Enabled *bool `json:"enabled,omitempty"`
	// Mark policy as default fallback (defaults to false).
	IsDefault *bool `json:"is_default,omitempty"`
	// Fallback strategy when no nodes match primary filters.
	FallbackStrategy string `json:"fallback_strategy,omitempty" maxLength:"64"`
	// Fallback edge node public IDs.
	FallbackNodeIDs []string `json:"fallback_node_ids,omitempty"`
	// Preset scoring mode override.
	Mode string `json:"mode,omitempty" maxLength:"32"`
	// Relative latency score weight as decimal string (for example 0.5).
	LatencyWeight string `json:"latency_weight,omitempty" maxLength:"16"`
	// Relative load score weight as decimal string (for example 0.25).
	LoadWeight string `json:"load_weight,omitempty" maxLength:"16"`
	// Relative geographic proximity weight as decimal string (for example 0.25).
	GeoWeight string `json:"geo_weight,omitempty" maxLength:"16"`
	// Apply node tag weights during scoring.
	UseTagWeights bool `json:"use_tag_weights,omitempty"`
	// Candidate edge node public ID filter list.
	NodeIDs []string `json:"node_ids,omitempty"`
	// Allowed ISO country codes filter list.
	Countries []string `json:"countries,omitempty"`
	// Allowed node tag slugs filter list.
	Tags []string `json:"tags,omitempty"`
	// Optional raw JDM JSON decision model when customizing rules directly.
	JDMJSON string `json:"jdm_json,omitempty"`
}

// SmartDNSPolicyValidateBody validates a preset or JDM JSON policy definition.
type SmartDNSPolicyValidateBody struct {
	// Strategy preset name (for example balanced, custom).
	StrategyType string `json:"strategy_type" binding:"required" minLength:"1" maxLength:"32"`
	// Optional preset scoring mode.
	Mode string `json:"mode,omitempty" maxLength:"32"`
	// Optional raw JDM JSON document to compile and validate.
	JDMJSON string `json:"jdm_json,omitempty"`
}

// SmartDNSSimulateBody executes an offline SmartDNS routing simulation.
type SmartDNSSimulateBody struct {
	// Target hostname to simulate.
	Domain string `json:"domain" binding:"required" minLength:"1" maxLength:"253"`
	// DNS record type: A or AAAA (defaults to A).
	QType string `json:"qtype,omitempty" enums:"A,AAAA"`
	// Simulated client IPv4 or IPv6 address.
	ClientIP string `json:"client_ip" binding:"required" minLength:"1" maxLength:"64"`
	// Optional explicit decimal policy_id to test against.
	PolicyID string `json:"policy_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Simulate EDNS Client Subnet presence.
	HasECS *bool `json:"has_ecs,omitempty"`
}

func registerSmartDNSBindings(handlers map[string]operationFunc) {
	handlers["openflare_smartdns_overview"] = getSmartDNSOverview
	handlers["openflare_smartdns_settings_get"] = getSmartDNSSettings
	handlers["openflare_smartdns_settings_update"] = updateSmartDNSSettings
	handlers["openflare_smartdns_delegation_verify"] = verifySmartDNSDelegation
	handlers["openflare_smartdns_delegation_apply"] = applySmartDNSDelegation
	handlers["openflare_smartdns_simulate"] = simulateSmartDNS
	handlers["openflare_smartdns_instance_list"] = listSmartDNSInstances
	handlers["openflare_smartdns_instance_create"] = createSmartDNSInstance
	handlers["openflare_smartdns_instance_update"] = updateSmartDNSInstance
	handlers["openflare_smartdns_instance_delete"] = deleteSmartDNSInstance
	handlers["openflare_smartdns_instance_quarantine"] = quarantineSmartDNSInstance
	handlers["openflare_smartdns_instance_unquarantine"] = unquarantineSmartDNSInstance
	handlers["openflare_smartdns_instance_request_update"] = requestSmartDNSInstanceUpdates
	handlers["openflare_smartdns_policy_list"] = listSmartDNSPolicies
	handlers["openflare_smartdns_policy_get"] = getSmartDNSPolicy
	handlers["openflare_smartdns_policy_create"] = createSmartDNSPolicy
	handlers["openflare_smartdns_policy_update"] = updateSmartDNSPolicy
	handlers["openflare_smartdns_policy_delete"] = deleteSmartDNSPolicy
	handlers["openflare_smartdns_policy_set_default"] = setDefaultSmartDNSPolicy
	handlers["openflare_smartdns_policy_validate"] = validateSmartDNSPolicy
}

func summarizeSmartDNSSettings(view *smartdns.SettingsView) SmartDNSSettingsSafe {
	if view == nil {
		return SmartDNSSettingsSafe{}
	}
	return SmartDNSSettingsSafe{
		Enabled:                 view.Enabled,
		DelegationDomain:        view.DelegationDomain,
		NSHosts:                 view.NSHosts,
		DefaultTTL:              view.DefaultTTL,
		SnapshotIntervalSeconds: view.SnapshotIntervalSeconds,
		UpdateRepo:              view.UpdateRepo,
	}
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
		MemoryUsagePercent: v.MemoryUsagePercent,
		RemoteUpdateSupported: v.RemoteUpdateSupported,
		UpdateChannel: v.UpdateChannel, UpdateStatus: v.UpdateStatus,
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
		JDMJSON:          p.JDMJSON,
		Revision:         p.Revision,
	}
}

func parseOptionalFloatPtr(raw, field string) (*float64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return nil, errors.New(field + " must be a valid decimal number")
	}
	return &parsed, nil
}

func mapSmartDNSInstanceInput(body SmartDNSInstanceBody) (cpdns.InstanceInput, error) {
	lat, err := parseOptionalFloatPtr(body.GeoLatitude, "geo_latitude")
	if err != nil {
		return cpdns.InstanceInput{}, err
	}
	lng, err := parseOptionalFloatPtr(body.GeoLongitude, "geo_longitude")
	if err != nil {
		return cpdns.InstanceInput{}, err
	}
	return cpdns.InstanceInput{
		Name:         body.Name,
		PublicAddr:   body.PublicAddr,
		ListenAddr:   body.ListenAddr,
		GeoName:      body.GeoName,
		GeoLatitude:  lat,
		GeoLongitude: lng,
	}, nil
}

func mapSmartDNSPolicyInput(body SmartDNSPolicyBody) (cpdns.PolicyInput, error) {
	cfg := cpdns.DefaultPolicyConfig(body.StrategyType)
	if strings.TrimSpace(body.Mode) != "" {
		cfg.Mode = strings.TrimSpace(body.Mode)
	}
	if w, err := parseOptionalFloatPtr(body.LatencyWeight, "latency_weight"); err != nil {
		return cpdns.PolicyInput{}, err
	} else if w != nil {
		cfg.Weights.Latency = *w
	}
	if w, err := parseOptionalFloatPtr(body.LoadWeight, "load_weight"); err != nil {
		return cpdns.PolicyInput{}, err
	} else if w != nil {
		cfg.Weights.Load = *w
	}
	if w, err := parseOptionalFloatPtr(body.GeoWeight, "geo_weight"); err != nil {
		return cpdns.PolicyInput{}, err
	} else if w != nil {
		cfg.Weights.Geo = *w
	}
	if body.UseTagWeights {
		cfg.UseTagWeights = true
	}
	if body.NodeIDs != nil {
		cfg.Filters.NodeIDs = body.NodeIDs
	}
	if body.Countries != nil {
		cfg.Filters.Countries = body.Countries
	}
	if body.Tags != nil {
		cfg.Filters.Tags = body.Tags
	}
	return cpdns.PolicyInput{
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
		Config:           cfg,
		JDMJSON:          body.JDMJSON,
	}, nil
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

// @ID openflare_smartdns_settings_get
// @Summary Get SmartDNS global settings
// @Description Return non-secret SmartDNS delegation and snapshot settings (discovery token omitted).
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=SmartDNSSettingsSafe}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"smartdns settings-get","scope":"dns:read","effect":"read"}
// @Router /api/v1/automation/smartdns/settings [get]
func getSmartDNSSettings(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	view, err := smartdns.GetSettings(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "get smartdns settings", err)
	}
	return summarizeSmartDNSSettings(view), nil
}

// @ID openflare_smartdns_settings_update
// @Summary Update SmartDNS global settings
// @Description Update SmartDNS delegation domain, nameservers, default TTL, or snapshot rebuild interval.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body SmartDNSSettingsBody true "SmartDNS settings update payload"
// @Success 200 {object} OperationResponse{data=SmartDNSSettingsSafe}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"smartdns settings-update","scope":"dns:write","effect":"write"}
// @Router /api/v1/automation/smartdns/settings [patch]
func updateSmartDNSSettings(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body SmartDNSSettingsBody
	if err := decodeBodyFields("openflare_smartdns_settings_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	view, err := smartdns.SaveSettings(ctx, smartdns.SettingsInput{
		Enabled:                 body.Enabled,
		DelegationDomain:        body.DelegationDomain,
		NSHosts:                 body.NSHosts,
		DefaultTTL:              body.DefaultTTL,
		SnapshotIntervalSeconds: body.SnapshotIntervalSeconds,
		UpdateRepo:              body.UpdateRepo,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "update smartdns settings", err)
	}
	return summarizeSmartDNSSettings(view), nil
}

// @ID openflare_smartdns_delegation_verify
// @Summary Verify live SmartDNS NS delegation
// @Description Resolve public NS records for delegation_domain and compare them against saved ns_hosts.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param delegation_domain query string false "Optional override delegation domain (defaults to saved delegation_domain)" maxlength(253)
// @Success 200 {object} OperationResponse{data=SmartDNSDelegationVerify}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"smartdns delegation-verify","scope":"dns:read","effect":"read"}
// @Router /api/v1/automation/smartdns/delegation/verify [get]
func verifySmartDNSDelegation(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	res, err := smartdns.VerifyDelegation(ctx, strings.TrimSpace(input["delegation_domain"]))
	if err != nil {
		return nil, resourceFailure(ctx, "verify smartdns delegation", err)
	}
	return res, nil
}

// @ID openflare_smartdns_delegation_apply
// @Summary Apply SmartDNS NS records at the parent DNS provider
// @Description Reconcile NS records for the saved delegation_domain using a matching Cloudflare or Aliyun DNS account.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body SmartDNSDelegationApplyBody true "Expected delegation settings confirmation"
// @Success 200 {object} OperationResponse{data=SmartDNSDelegationApply}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns delegation-apply","scope":"dns:write","effect":"write"}
// @Router /api/v1/automation/smartdns/delegation/apply [post]
func applySmartDNSDelegation(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body SmartDNSDelegationApplyBody
	if err := decodeBodyFields("openflare_smartdns_delegation_apply", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	res, err := smartdns.ApplyDelegation(ctx, smartdns.DelegationApplyInput{
		Domain: strings.TrimSpace(body.DelegationDomain),
		Hosts:  body.NSHosts,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "apply smartdns delegation", err)
	}
	return res, nil
}

// @ID openflare_smartdns_simulate
// @Summary Simulate SmartDNS routing resolution
// @Description Evaluate SmartDNS Geo/ASN detection, policy branches, and 4-stage node scoring for a client IP and domain.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param domain query string true "Target hostname to simulate" minlength(1) maxlength(253)
// @Param qtype query string false "DNS record type: A or AAAA (defaults to A)" Enums(A,AAAA) default(A)
// @Param client_ip query string true "Simulated client IPv4 or IPv6 address" minlength(1) maxlength(64)
// @Param policy_id query string false "Optional explicit decimal policy_id to test against"
// @Param has_ecs query boolean false "Simulate EDNS Client Subnet presence"
// @Success 200 {object} OperationResponse{data=SmartDNSSimulateSummary}
// @Failure 400,401,403,404,500 {object} OperationResponse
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
	res, err := smartdns.SimulateResolution(ctx, smartdns.SimulateInput{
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
// @Description List embedded and standalone SmartDNS instances without exposing worker access tokens.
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

// @ID openflare_smartdns_instance_create
// @Summary Create a standalone SmartDNS worker instance
// @Description Register a standalone SmartDNS worker instance without returning plaintext tokens or install commands.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body SmartDNSInstanceBody true "SmartDNS instance metadata"
// @Success 200 {object} OperationResponse{data=SmartDNSInstanceWriteResult}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns instance-create","scope":"dns:write","effect":"write"}
// @Router /api/v1/automation/smartdns/instances [post]
func createSmartDNSInstance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body SmartDNSInstanceBody
	if err := decodeBodyFields("openflare_smartdns_instance_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	in, err := mapSmartDNSInstanceInput(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := cpdns.CreateInstance(ctx, in)
	if err != nil {
		return nil, resourceFailure(ctx, "create smartdns instance", err)
	}
	return SmartDNSInstanceWriteResult{Instance: summarizeSmartDNSInstance(*view), State: stateCreated}, nil
}

// @ID openflare_smartdns_instance_update
// @Summary Update a SmartDNS worker instance
// @Description Update address or geo metadata of a SmartDNS instance.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param instance_record_id path string true "Decimal SmartDNS instance record ID"
// @Param body body SmartDNSInstanceBody true "Updated SmartDNS instance metadata"
// @Success 200 {object} OperationResponse{data=SmartDNSInstanceWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns instance-update","scope":"dns:write","effect":"write","parameters":{"instance_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/instances/{instance_record_id} [patch]
func updateSmartDNSInstance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "instance_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body SmartDNSInstanceBody
	if err := decodeBodyFields("openflare_smartdns_instance_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	in, err := mapSmartDNSInstanceInput(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := cpdns.UpdateInstance(ctx, id, in)
	if err != nil {
		return nil, resourceFailure(ctx, "update smartdns instance", err)
	}
	return SmartDNSInstanceWriteResult{Instance: summarizeSmartDNSInstance(*view), State: stateUpdated}, nil
}

// @ID openflare_smartdns_instance_delete
// @Summary Delete a standalone SmartDNS worker instance
// @Description Delete a registered standalone SmartDNS instance record.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param instance_record_id path string true "Decimal SmartDNS instance record ID"
// @Success 200 {object} OperationResponse{data=SmartDNSResourceState}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns instance-delete","scope":"dns:write","effect":"write","parameters":{"instance_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/instances/{instance_record_id} [delete]
func deleteSmartDNSInstance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "instance_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := cpdns.DeleteInstance(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete smartdns instance", err)
	}
	return SmartDNSResourceState{TargetID: decimalID(id), State: stateDeleted}, nil
}

// @ID openflare_smartdns_instance_quarantine
// @Summary Quarantine a SmartDNS worker instance
// @Description Isolate a SmartDNS instance and drop its active control-plane sessions.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param instance_record_id path string true "Decimal SmartDNS instance record ID"
// @Param body body SmartDNSInstanceQuarantineBody true "Optional quarantine reason"
// @Success 200 {object} OperationResponse{data=SmartDNSInstanceWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns instance-quarantine","scope":"dns:write","effect":"write","parameters":{"instance_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/instances/{instance_record_id}/quarantine [post]
func quarantineSmartDNSInstance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "instance_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body SmartDNSInstanceQuarantineBody
	if err := decodeBodyFields("openflare_smartdns_instance_quarantine", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	view, err := cpdns.QuarantineInstance(ctx, id, body.Reason)
	if err != nil {
		return nil, resourceFailure(ctx, "quarantine smartdns instance", err)
	}
	return SmartDNSInstanceWriteResult{Instance: summarizeSmartDNSInstance(*view), State: "quarantined"}, nil
}

// @ID openflare_smartdns_instance_unquarantine
// @Summary Unquarantine a SmartDNS worker instance
// @Description Clear quarantine state on a SmartDNS instance without returning rotated plaintext credentials.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param instance_record_id path string true "Decimal SmartDNS instance record ID"
// @Success 200 {object} OperationResponse{data=SmartDNSInstanceWriteResult}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"smartdns instance-unquarantine","scope":"dns:write","effect":"write","parameters":{"instance_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/instances/{instance_record_id}/unquarantine [post]
func unquarantineSmartDNSInstance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "instance_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := cpdns.UnquarantineInstance(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "unquarantine smartdns instance", err)
	}
	return SmartDNSInstanceWriteResult{Instance: summarizeSmartDNSInstance(*view), State: "unquarantined"}, nil
}

// @ID openflare_smartdns_instance_request_update
// @Summary Request software updates on SmartDNS instances
// @Description Queue binary self-updates on the selected standalone SmartDNS worker instances.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body SmartDNSInstanceUpdateBody true "Instance IDs and release channel"
// @Success 200 {object} OperationResponse{data=SmartDNSInstanceUpdateResult}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns instance-update-binary","scope":"dns:write","effect":"write"}
// @Router /api/v1/automation/smartdns/instances/update [post]
func requestSmartDNSInstanceUpdates(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body SmartDNSInstanceUpdateBody
	if err := decodeBodyFields("openflare_smartdns_instance_request_update", input, &body); err != nil {
		return nil, invalidArguments(err)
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
	return res, nil
}

// @ID openflare_smartdns_policy_list
// @Summary List SmartDNS routing policies
// @Description List all configured SmartDNS routing policies in evaluation priority order.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=SmartDNSPolicyList}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"smartdns policies","scope":"dns:read","effect":"read"}
// @Router /api/v1/automation/smartdns/policies [get]
func listSmartDNSPolicies(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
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

// @ID openflare_smartdns_policy_get
// @Summary Get a SmartDNS routing policy
// @Description Return one SmartDNS routing policy, its weights/filters, and compiled JDM model.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param policy_id path string true "Decimal SmartDNS policy ID"
// @Success 200 {object} OperationResponse{data=SmartDNSPolicySummary}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"smartdns policy-get","scope":"dns:read","effect":"read","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/policies/{policy_id} [get]
func getSmartDNSPolicy(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := cpdns.GetPolicy(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get smartdns policy", err)
	}
	return summarizeSmartDNSPolicy(item), nil
}

// @ID openflare_smartdns_policy_create
// @Summary Create a SmartDNS routing policy
// @Description Create a preset or JDM-backed SmartDNS routing policy and trigger snapshot publication.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body SmartDNSPolicyBody true "SmartDNS policy definition"
// @Success 200 {object} OperationResponse{data=SmartDNSPolicyWriteResult}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns policy-create","scope":"dns:write","effect":"write"}
// @Router /api/v1/automation/smartdns/policies [post]
func createSmartDNSPolicy(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body SmartDNSPolicyBody
	if err := decodeBodyFields("openflare_smartdns_policy_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	in, err := mapSmartDNSPolicyInput(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := cpdns.CreatePolicy(ctx, in)
	if err != nil {
		return nil, resourceFailure(ctx, "create smartdns policy", err)
	}
	return SmartDNSPolicyWriteResult{Policy: summarizeSmartDNSPolicy(view), State: stateCreated}, nil
}

// @ID openflare_smartdns_policy_update
// @Summary Update a SmartDNS routing policy
// @Description Update SmartDNS routing rules, scope, weights, or JDM JSON for an existing policy.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param policy_id path string true "Decimal SmartDNS policy ID"
// @Param body body SmartDNSPolicyBody true "Updated SmartDNS policy definition"
// @Success 200 {object} OperationResponse{data=SmartDNSPolicyWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"smartdns policy-update","scope":"dns:write","effect":"write","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/policies/{policy_id} [patch]
func updateSmartDNSPolicy(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body SmartDNSPolicyBody
	if err := decodeBodyFields("openflare_smartdns_policy_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	in, err := mapSmartDNSPolicyInput(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := cpdns.UpdatePolicy(ctx, id, in)
	if err != nil {
		return nil, resourceFailure(ctx, "update smartdns policy", err)
	}
	return SmartDNSPolicyWriteResult{Policy: summarizeSmartDNSPolicy(view), State: stateUpdated}, nil
}

// @ID openflare_smartdns_policy_delete
// @Summary Delete a SmartDNS routing policy
// @Description Delete a non-default SmartDNS routing policy.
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
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"smartdns policy-default","scope":"dns:write","effect":"write","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/smartdns/policies/{policy_id}/default [post]
func setDefaultSmartDNSPolicy(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := cpdns.SetDefaultPolicy(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "set default smartdns policy", err)
	}
	return SmartDNSResourceState{TargetID: decimalID(id), State: "default"}, nil
}

// @ID openflare_smartdns_policy_validate
// @Summary Validate a SmartDNS routing policy
// @Description Compile and validate a preset strategy or raw JDM JSON decision table without persisting it.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param strategy_type query string true "Strategy preset name (for example balanced, latency, geo, static, custom)" minlength(1) maxlength(32)
// @Param mode query string false "Optional preset scoring mode" maxlength(32)
// @Param jdm_json query string false "Optional raw JDM JSON document to compile and validate"
// @Success 200 {object} OperationResponse{data=SmartDNSPolicyValidateResult}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"smartdns policy-validate","scope":"dns:read","effect":"read"}
// @Router /api/v1/automation/smartdns/policies/validate [get]
func validateSmartDNSPolicy(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	strategyType := strings.TrimSpace(input["strategy_type"])
	cfg := cpdns.DefaultPolicyConfig(strategyType)
	if mode := strings.TrimSpace(input["mode"]); mode != "" {
		cfg.Mode = mode
	}
	res, err := cpdns.ValidatePolicyGraph(cpdns.PolicyValidateInput{
		StrategyType: strategyType,
		Config:       cfg,
		JDMJSON:      input["jdm_json"],
	})
	if err != nil {
		return nil, resourceFailure(ctx, "validate smartdns policy", err)
	}
	return res, nil
}
