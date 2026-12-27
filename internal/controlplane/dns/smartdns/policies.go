// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"gorm.io/gorm"
)

// PolicyInput is the admin create/update payload for a SmartDNS routing policy.
type PolicyInput struct {
	Name             string       `json:"name"`
	Description      string       `json:"description"`
	ScopeType        string       `json:"scope_type"`
	ScopeDomains     []string     `json:"scope_domains"`
	StrategyType     string       `json:"strategy_type"`
	Priority         int          `json:"priority"`
	TTL              int          `json:"ttl"`
	MaxAnswers       int          `json:"max_answers"`
	Enabled          *bool        `json:"enabled"`
	IsDefault        *bool        `json:"is_default"`
	FallbackStrategy string       `json:"fallback_strategy"`
	FallbackNodeIDs  []string     `json:"fallback_node_ids"`
	Config           PolicyConfig `json:"config"`
	JDMJSON          string       `json:"jdm_json"`
} // @name apps_openflare_smartdns.PolicyInput

// PolicyView is the admin-facing SmartDNS policy representation.
type PolicyView struct {
	CNAMETargets     []string     `json:"cname_targets,omitempty"`
	ID               uint         `json:"id"`
	Name             string       `json:"name"`
	Description      string       `json:"description"`
	ScopeType        string       `json:"scope_type"`
	ScopeDomains     []string     `json:"scope_domains"`
	StrategyType     string       `json:"strategy_type"`
	Priority         int          `json:"priority"`
	TTL              int          `json:"ttl"`
	MaxAnswers       int          `json:"max_answers"`
	Enabled          bool         `json:"enabled"`
	IsDefault        bool         `json:"is_default"`
	FallbackStrategy string       `json:"fallback_strategy"`
	FallbackNodeIDs  []string     `json:"fallback_node_ids"`
	Config           PolicyConfig `json:"config"`
	JDMJSON          string       `json:"jdm_json"`
	Revision         int          `json:"revision"`
	CreatedAt        time.Time    `json:"created_at"`
	UpdatedAt        time.Time    `json:"updated_at"`
} // @name apps_openflare_smartdns.PolicyView

// PolicyValidateInput validates a visual flow graph or raw JDM JSON payload.
type PolicyValidateInput struct {
	PolicyID     uint         `json:"policy_id,omitempty"`
	StrategyType string       `json:"strategy_type"`
	Config       PolicyConfig `json:"config"`
	JDMJSON      string       `json:"jdm_json"`
} // @name apps_openflare_smartdns.PolicyValidateInput

// PolicyValidateResult reports compilation/validation results and normalized JDM JSON.
type PolicyValidateResult struct {
	Valid       bool   `json:"valid"`
	CompiledJDM string `json:"compiled_jdm"`
} // @name apps_openflare_smartdns.PolicyValidateResult

func toPolicyView(p *store.Policy) *PolicyView {
	if p == nil {
		return nil
	}
	cfg := DefaultPolicyConfig(p.StrategyType)
	if strings.TrimSpace(p.ConfigJSON) != "" && p.ConfigJSON != "{}" {
		_ = json.Unmarshal([]byte(p.ConfigJSON), &cfg)
	}
	return &PolicyView{
		CNAMETargets:     AliasTargets(p.JDMJSON),
		ID:               p.ID,
		Name:             p.Name,
		Description:      p.Description,
		ScopeType:        p.ScopeType,
		ScopeDomains:     policyStringList(p.ScopeDomainsJSON),
		StrategyType:     p.StrategyType,
		Priority:         p.Priority,
		TTL:              p.TTL,
		MaxAnswers:       p.MaxAnswers,
		Enabled:          p.Enabled,
		IsDefault:        p.IsDefault,
		FallbackStrategy: p.FallbackStrategy,
		FallbackNodeIDs:  policyStringList(p.FallbackNodeIDsJSON),
		Config:           cfg,
		JDMJSON:          p.JDMJSON,
		Revision:         p.Revision,
		CreatedAt:        p.CreatedAt,
		UpdatedAt:        p.UpdatedAt,
	}
}

// ListPolicies returns all configured SmartDNS policies.
func ListPolicies(ctx context.Context) ([]PolicyView, error) {
	rows, err := store.ListPolicies(ctx, false)
	if err != nil {
		return nil, err
	}
	views := make([]PolicyView, 0, len(rows))
	for i := range rows {
		views = append(views, *toPolicyView(&rows[i]))
	}
	return views, nil
}

// GetPolicy returns a single SmartDNS policy by ID.
func GetPolicy(ctx context.Context, id uint) (*PolicyView, error) {
	row, err := store.GetDNSPolicyByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newDomainError(http.StatusNotFound, PolicyNotFoundMessage)
		}
		return nil, err
	}
	return toPolicyView(row), nil
}

// CreatePolicy validates, compiles, and persists a new SmartDNS routing policy.
func CreatePolicy(ctx context.Context, input PolicyInput, check AliasCheck) (*PolicyView, error) {
	item, err := buildPolicyModel(nil, input)
	if err != nil {
		return nil, err
	}
	if err := checkPublication(ctx, item.ID, item.JDMJSON, item.Enabled, check); err != nil {
		return nil, err
	}
	if err := store.CreateDNSPolicy(ctx, item); err != nil {
		return nil, err
	}
	listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: policyChangedReason})
	return toPolicyView(item), nil
}

// UpdatePolicy validates, recompiles, and saves updates to an existing SmartDNS policy.
func UpdatePolicy(ctx context.Context, id uint, input PolicyInput, check AliasCheck) (*PolicyView, error) {
	existing, err := store.GetDNSPolicyByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newDomainError(http.StatusNotFound, PolicyNotFoundMessage)
		}
		return nil, err
	}
	item, err := buildPolicyModel(existing, input)
	if err != nil {
		return nil, err
	}
	if err := checkPublication(ctx, item.ID, item.JDMJSON, item.Enabled, check); err != nil {
		return nil, err
	}
	item.Revision = existing.Revision + 1
	if err := store.SaveDNSPolicy(ctx, item); err != nil {
		return nil, err
	}
	listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: policyChangedReason})
	return toPolicyView(item), nil
}

// DeletePolicy deletes a SmartDNS policy after ensuring it is neither default nor referenced by Cloudflare groups.
func DeletePolicy(ctx context.Context, id uint) error {
	existing, err := store.GetDNSPolicyByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return newDomainError(http.StatusNotFound, PolicyNotFoundMessage)
		}
		return err
	}
	if existing.IsDefault {
		return newDomainError(http.StatusBadRequest, errPolicyDefaultLocked)
	}
	inUse, err := pointing.SmartDNSPolicyInUse(ctx, id)
	if err != nil {
		return err
	}
	if inUse {
		return newDomainError(http.StatusConflict, errPolicyInUse)
	}
	if err := store.DeleteDNSPolicy(ctx, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return newDomainError(http.StatusNotFound, PolicyNotFoundMessage)
		}
		return err
	}
	listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: policyChangedReason})
	return nil
}

// SetDefaultPolicy marks a policy as the default enabled fallback policy.
func SetDefaultPolicy(ctx context.Context, id uint, check AliasCheck) error {
	policy, err := GetStoredSnapshotPolicy(ctx, id)
	if err != nil {
		return err
	}
	if err := checkPublication(ctx, id, policy.JDMJSON, true, check); err != nil {
		return err
	}
	if err := store.SetDefaultDNSPolicy(ctx, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return newDomainError(http.StatusNotFound, PolicyNotFoundMessage)
		}
		return err
	}
	listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: policyChangedReason})
	return nil
}

// ValidatePolicyGraph compiles and validates a policy config / visual flow graph / JDM JSON without persisting it.
func ValidatePolicyGraph(input PolicyValidateInput) (*PolicyValidateResult, error) {
	jdm, err := resolveAndCompilePolicyJDM(input.StrategyType, input.Config, input.JDMJSON)
	if err != nil {
		return nil, err
	}
	return &PolicyValidateResult{
		Valid:       true,
		CompiledJDM: jdm,
	}, nil
}

// PreviewPolicy validates, compiles, and checks CNAME route conflicts for a policy write without persisting it.
func PreviewPolicy(ctx context.Context, id uint, input PolicyInput, check AliasCheck) (*PolicyValidateResult, error) {
	var existing *store.Policy
	if id > 0 {
		var err error
		existing, err = store.GetDNSPolicyByID(ctx, id)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, newDomainError(http.StatusNotFound, PolicyNotFoundMessage)
			}
			return nil, err
		}
	}
	item, err := buildPolicyModel(existing, input)
	if err != nil {
		return nil, err
	}
	if err := checkPublication(ctx, id, item.JDMJSON, true, check); err != nil {
		return nil, err
	}
	return &PolicyValidateResult{
		Valid:       true,
		CompiledJDM: item.JDMJSON,
	}, nil
}

const (
	policyChangedReason     = "policy_changed"
	maxPolicyNameLength     = 128
	defaultPolicyPriority   = 100
	defaultPolicyMaxAnswers = 1
	minPolicyMaxAnswers     = 1
	maxPolicyMaxAnswers     = 16
)

type normalizedPolicyCore struct {
	name         string
	scopeType    string
	scopeDomains []string
	strategyType string
	fallback     string
	ttl          int
	maxAnswers   int
	priority     int
}

func buildPolicyModel(existing *store.Policy, input PolicyInput) (*store.Policy, error) {
	core, err := validatePolicyCore(input)
	if err != nil {
		return nil, err
	}
	jdmJSON, err := resolveAndCompilePolicyJDM(core.strategyType, input.Config, input.JDMJSON)
	if err != nil {
		return nil, err
	}
	if core.scopeType == model.DNSPolicyScopeDomains {
		for _, target := range AliasTargets(jdmJSON) {
			for _, scope := range core.scopeDomains {
				if scope == target || (strings.HasPrefix(scope, "*.") && strings.HasSuffix(target, scope[1:])) {
					return nil, newDomainError(http.StatusBadRequest, "CNAME target matches the policy domain: "+target)
				}
			}
		}
	}
	cfg := normalizePolicyConfig(core.strategyType, input.Config)
	return assemblePolicyModel(existing, input, core, cfg, jdmJSON), nil
}

func validatePolicyCore(input PolicyInput) (normalizedPolicyCore, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" || len([]rune(name)) > maxPolicyNameLength {
		return normalizedPolicyCore{}, newDomainError(http.StatusBadRequest, errPolicyNameRequired)
	}
	scopeType := strings.ToLower(strings.TrimSpace(input.ScopeType))
	if scopeType == "" {
		scopeType = model.DNSPolicyScopeAll
	}
	if scopeType != model.DNSPolicyScopeAll && scopeType != model.DNSPolicyScopeDomains {
		return normalizedPolicyCore{}, newDomainError(http.StatusBadRequest, errPolicyScopeInvalid)
	}
	scopeDomains := NormalizeDomainList(input.ScopeDomains)
	if scopeType == model.DNSPolicyScopeDomains && len(scopeDomains) == 0 {
		return normalizedPolicyCore{}, newDomainError(http.StatusBadRequest, errPolicyScopeDomainEmpty)
	}
	strategyType, err := validateStrategyType(input.StrategyType)
	if err != nil {
		return normalizedPolicyCore{}, err
	}
	fallback, err := validateFallbackStrategy(input.FallbackStrategy)
	if err != nil {
		return normalizedPolicyCore{}, err
	}
	ttl := input.TTL
	if ttl == 0 {
		ttl = DefaultTTL
	}
	if ttl < MinTTL || ttl > MaxTTL {
		return normalizedPolicyCore{}, newDomainError(http.StatusBadRequest, errPolicyTTLInvalid)
	}
	maxAnswers := input.MaxAnswers
	if maxAnswers == 0 {
		maxAnswers = defaultPolicyMaxAnswers
	}
	if maxAnswers < minPolicyMaxAnswers || maxAnswers > maxPolicyMaxAnswers {
		return normalizedPolicyCore{}, newDomainError(http.StatusBadRequest, errPolicyMaxAnswersInvalid)
	}
	priority := input.Priority
	if priority <= 0 {
		priority = defaultPolicyPriority
	}
	return normalizedPolicyCore{
		name:         name,
		scopeType:    scopeType,
		scopeDomains: scopeDomains,
		strategyType: strategyType,
		fallback:     fallback,
		ttl:          ttl,
		maxAnswers:   maxAnswers,
		priority:     priority,
	}, nil
}

func validateStrategyType(raw string) (string, error) {
	strategyType := strings.ToLower(strings.TrimSpace(raw))
	if strategyType == "" {
		return model.DNSPolicyStrategySmart, nil
	}
	switch strategyType {
	case model.DNSPolicyStrategySmart, model.DNSPolicyStrategyLoadBalance, model.DNSPolicyStrategyCustom:
		return strategyType, nil
	default:
		return "", newDomainError(http.StatusBadRequest, errPolicyStrategyInvalid)
	}
}

func validateFallbackStrategy(raw string) (string, error) {
	fallback := strings.ToLower(strings.TrimSpace(raw))
	if fallback == "" {
		return model.DNSPolicyFallbackSmart, nil
	}
	switch fallback {
	case model.DNSPolicyFallbackSmart, model.DNSPolicyFallbackLoadBalance, model.DNSPolicyFallbackStaticNodes, model.DNSPolicyFallbackAllHealthy:
		return fallback, nil
	default:
		return "", newDomainError(http.StatusBadRequest, errPolicyFallbackInvalid)
	}
}

func normalizePolicyConfig(strategyType string, cfg PolicyConfig) PolicyConfig {
	if strings.TrimSpace(cfg.Mode) == "" {
		if strategyType == model.DNSPolicyStrategyLoadBalance {
			cfg.Mode = model.DNSPolicyStrategyLoadBalance
		} else {
			cfg.Mode = model.DNSPolicyStrategySmart
		}
	}
	if cfg.Weights.Latency == 0 && cfg.Weights.Load == 0 && cfg.Weights.Geo == 0 {
		cfg.Weights = DefaultPolicyConfig(strategyType).Weights
	}
	if cfg.Filters.NodeIDs == nil {
		cfg.Filters.NodeIDs = []string{}
	}
	if cfg.Filters.Countries == nil {
		cfg.Filters.Countries = []string{}
	}
	if cfg.Filters.Tags == nil {
		cfg.Filters.Tags = []string{}
	}
	return cfg
}

func assemblePolicyModel(
	existing *store.Policy,
	input PolicyInput,
	core normalizedPolicyCore,
	cfg PolicyConfig,
	jdmJSON string,
) *store.Policy {
	scopeJSON, _ := json.Marshal(core.scopeDomains)
	fbIDs := normalizeStringSlice(input.FallbackNodeIDs)
	fbJSON, _ := json.Marshal(fbIDs)
	cfgJSON, _ := json.Marshal(cfg)

	item := &store.Policy{}
	if existing != nil {
		*item = *existing
	}
	item.Name = core.name
	item.Description = strings.TrimSpace(input.Description)
	item.ScopeType = core.scopeType
	item.ScopeDomainsJSON = string(scopeJSON)
	item.StrategyType = core.strategyType
	item.Priority = core.priority
	item.TTL = core.ttl
	item.MaxAnswers = core.maxAnswers
	if input.Enabled != nil {
		item.Enabled = *input.Enabled
	} else if existing == nil {
		item.Enabled = true
	}
	if input.IsDefault != nil {
		item.IsDefault = *input.IsDefault
	}
	if item.IsDefault {
		item.Enabled = true
	}
	item.FallbackStrategy = core.fallback
	item.FallbackNodeIDsJSON = string(fbJSON)
	item.ConfigJSON = string(cfgJSON)
	item.JDMJSON = jdmJSON
	if item.Revision <= 0 {
		item.Revision = 1
	}
	return item
}

func resolveAndCompilePolicyJDM(strategyType string, cfg PolicyConfig, rawJDM string) (string, error) {
	if cfg.Graph != nil && len(cfg.Graph.Nodes) > 0 {
		return CompileFlowGraphToJDM(*cfg.Graph)
	}
	if trimmed := strings.TrimSpace(rawJDM); trimmed != "" && trimmed != "{}" {
		doc, err := ValidateJDMJSON(trimmed)
		if err != nil {
			return "", err
		}
		if len(doc.aliases()) > 0 {
			normalized, err := json.Marshal(doc)
			return string(normalized), err
		}
		return trimmed, nil
	}
	return CompilePresetJDM(strategyType, cfg)
}

func normalizeStringSlice(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, s := range items {
		t := strings.TrimSpace(s)
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

// CountActivePolicies reports the number of enabled SmartDNS policies.
func CountActivePolicies(ctx context.Context) (int, error) {
	return store.CountEnabledPolicies(ctx)
}

// LookupPolicyName resolves a policy reference without loading its configuration.
func LookupPolicyName(ctx context.Context, id uint) (name string, exists bool, err error) {
	name, err = store.PolicyName(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", false, nil
	}
	return name, err == nil, err
}

func policyStringList(raw string) []string {
	items := []string{}
	// Existing policies may predate normalized lists. Publish an empty list when absent.
	_ = json.Unmarshal([]byte(raw), &items)
	if items == nil {
		return []string{}
	}
	return items
}

// ListSnapshotPolicies compiles the enabled policies for DNS publication.
func ListSnapshotPolicies(ctx context.Context) ([]protocol.DNSSnapshotPolicy, error) {
	dbPolicies, err := store.ListPolicies(ctx, true)
	if err != nil {
		return nil, err
	}
	snapPolicies := make([]protocol.DNSSnapshotPolicy, 0, len(dbPolicies))
	for _, p := range dbPolicies {
		snapPolicies = append(snapPolicies, projectSnapshotPolicy(&p, compileFallbackJDM(&p)))
	}
	return snapPolicies, nil
}

// GetStoredSnapshotPolicy projects a named policy for simulation, including disabled policies.
func GetStoredSnapshotPolicy(ctx context.Context, id uint) (protocol.DNSSnapshotPolicy, error) {
	p, err := store.GetDNSPolicyByID(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return protocol.DNSSnapshotPolicy{}, newDomainError(http.StatusNotFound, PolicyNotFoundMessage)
	}
	if err != nil {
		return protocol.DNSSnapshotPolicy{}, err
	}
	return projectSnapshotPolicy(p, compileFallbackJDM(p)), nil
}

func compileFallbackJDM(p *store.Policy) string {
	jdmJSON := strings.TrimSpace(p.JDMJSON)
	if jdmJSON == "" || jdmJSON == "{}" {
		var cfg PolicyConfig
		_ = json.Unmarshal([]byte(p.ConfigJSON), &cfg)
		if compiled, err := CompilePresetJDM(p.StrategyType, cfg); err == nil {
			return compiled
		}
	}
	return jdmJSON
}

func projectSnapshotPolicy(p *store.Policy, jdmJSON string) protocol.DNSSnapshotPolicy {
	return protocol.DNSSnapshotPolicy{
		ID:              p.ID,
		Name:            p.Name,
		ScopeType:       p.ScopeType,
		ScopeDomains:    policyStringList(p.ScopeDomainsJSON),
		StrategyType:    p.StrategyType,
		Priority:        p.Priority,
		TTL:             p.TTL,
		MaxAnswers:      p.MaxAnswers,
		IsDefault:       p.IsDefault,
		FallbackStrat:   p.FallbackStrategy,
		FallbackNodeIDs: policyStringList(p.FallbackNodeIDsJSON),
		JDMJSON:         jdmJSON,
		Revision:        p.Revision,
	}
}
