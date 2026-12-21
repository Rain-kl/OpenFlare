// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package performance manages node performance policies and assignments.
package performance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpperf "github.com/Rain-kl/OpenFlare/internal/controlplane/performance"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/openflare/performance"
)

const (
	errInvalidParams   = "Invalid performance policy parameters"
	errPolicyNotFound  = "Performance policy not found"
	errPolicyOperation = "Could not complete the performance policy operation"
	errInvalidNodes    = "All selected nodes must be OpenFlare Edge nodes"
	errDefaultPolicy   = "The default policy is inherited automatically"
)

var errInvalidPolicy = errors.New("invalid performance policy parameters")

// IsInvalidPolicy distinguishes validation errors from infrastructure failures.
func IsInvalidPolicy(err error) bool { return errors.Is(err, errInvalidPolicy) }

type policyRequest struct {
	Name     string                     `json:"name" binding:"required"`
	Settings map[string]json.RawMessage `json:"settings" swaggertype:"object"`
}

type assignmentRequest struct {
	NodeIDs []string `json:"node_ids" binding:"required,max=10000,dive,required,max=64"`
}

// PolicyView describes a performance policy and its resolved settings.
type PolicyView struct {
	ID        uint                 `json:"id"`
	Name      string               `json:"name"`
	IsDefault bool                 `json:"is_default"`
	Settings  performance.Settings `json:"settings"`
}

// PolicyList includes the saved policies, node assignments, and parameter definitions.
type PolicyList struct {
	Policies   []PolicyView                   `json:"policies"`
	Nodes      []cpnode.PerformanceAssignment `json:"nodes"`
	Parameters []performance.Parameter        `json:"parameters"`
}

// ListPolicies reads policy settings and current Pingora node assignments.
func ListPolicies(ctx context.Context) (*PolicyList, error) {
	records, nodes, err := cpperf.ListPolicies(ctx)
	if err != nil {
		return nil, err
	}
	policies := make([]PolicyView, 0, len(records))
	for _, record := range records {
		settings, decodeErr := performance.Decode(record.SettingsJSON)
		if decodeErr != nil {
			return nil, fmt.Errorf("decode performance policy %d: %w", record.ID, decodeErr)
		}
		policies = append(policies, PolicyView{ID: record.ID, Name: record.Name, IsDefault: record.IsDefault(), Settings: settings})
	}
	return &PolicyList{Policies: policies, Nodes: nodes, Parameters: performance.Parameters}, nil
}

// SetParameter validates and updates one setting without replacing the policy.
func SetParameter(ctx context.Context, id uint, key, value string) (any, error) {
	var raw json.RawMessage
	found := false
	for _, parameter := range performance.Parameters {
		if parameter.Key != key {
			continue
		}
		found = true
		if _, isString := parameter.Default.(string); isString {
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			raw = encoded
		} else {
			raw = json.RawMessage(value)
		}
		break
	}
	if !found {
		return nil, fmt.Errorf("%w: use a parameter key from performance list", errInvalidPolicy)
	}
	var result any
	err := cpperf.EditSettings(ctx, id, func(encoded string) (string, error) {
		var current map[string]json.RawMessage
		if err := json.Unmarshal([]byte(encoded), &current); err != nil {
			return "", err
		}
		if current == nil {
			current = make(map[string]json.RawMessage)
		}
		current[key] = raw
		settings, err := performance.Normalize(current)
		if err != nil {
			return "", fmt.Errorf("%w: %w", errInvalidPolicy, err)
		}
		result = settings[key]
		updated, err := json.Marshal(current)
		return string(updated), err
	})
	if err != nil {
		return nil, err
	}
	websocket.NotifyAgentConfigChanged(ctx)
	return result, nil
}

// PolicyRequest describes a create or full-update payload for a performance policy.
type PolicyRequest = policyRequest

// SavePolicy validates and creates or updates a performance policy.
func SavePolicy(ctx context.Context, id uint, request PolicyRequest) (*PolicyView, error) {
	return savePolicy(ctx, id, request)
}

// AssignPolicy replaces the edge nodes assigned to a performance policy.
func AssignPolicy(ctx context.Context, id uint, nodeIDs []string) error {
	return assignPolicy(ctx, id, nodeIDs)
}

// DeletePolicy removes a non-default performance policy and clears its assignments.
func DeletePolicy(ctx context.Context, id uint) error {
	return deletePolicy(ctx, id)
}

func (request policyRequest) validated(normalize func(map[string]json.RawMessage) (performance.Settings, error)) (*PolicyView, string, error) {
	name := strings.TrimSpace(request.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return nil, "", fmt.Errorf("%w: name must contain 1 to 100 characters", errInvalidPolicy)
	}
	settings, err := normalize(request.Settings)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", errInvalidPolicy, err)
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return nil, "", err
	}
	return &PolicyView{Name: name, Settings: settings}, string(encoded), nil
}

func savePolicy(ctx context.Context, id uint, request policyRequest) (*PolicyView, error) {
	view, encoded, err := request.validated(performance.Normalize)
	if err != nil {
		return nil, err
	}
	record := cpperf.Policy{ID: id, Name: view.Name, SettingsJSON: encoded}
	if id == 0 {
		err = cpperf.CreatePolicy(ctx, &record)
	} else {
		err = cpperf.UpdatePolicy(ctx, &record)
		if err == nil {
			websocket.NotifyAgentConfigChanged(ctx)
		}
	}
	if err != nil {
		return nil, err
	}
	view.ID, view.IsDefault = record.ID, record.IsDefault()
	return view, nil
}

func assignPolicy(ctx context.Context, id uint, nodeIDs []string) error {
	seen := make(map[string]struct{}, len(nodeIDs))
	for _, nodeID := range nodeIDs {
		if _, exists := seen[nodeID]; exists {
			return cpperf.ErrInvalidPerformancePolicyNodes
		}
		seen[nodeID] = struct{}{}
	}
	if err := cpperf.AssignPolicy(ctx, id, nodeIDs); err != nil {
		return err
	}
	websocket.NotifyAgentConfigChanged(ctx)
	return nil
}

func deletePolicy(ctx context.Context, id uint) error {
	if err := cpperf.DeletePolicy(ctx, id); err != nil {
		return err
	}
	websocket.NotifyAgentConfigChanged(ctx)
	return nil
}

// SitePolicyList exposes sparse settings and bindings, including disabled sites.
type SitePolicyList struct {
	RuleParameters     []performance.Parameter      `json:"rule_parameters"`
	ResponseParameters []performance.Parameter      `json:"response_parameters"`
	Policies           []PolicyView                 `json:"policies"`
	Sites              []site.PerformanceAssignment `json:"sites"`
	Parameters         []performance.Parameter      `json:"parameters"`
}

// ListSitePolicies returns saved site performance policies, site assignments, and parameter schemas.
func ListSitePolicies(ctx context.Context) (*SitePolicyList, error) {
	records, sites, err := site.ListPerformancePolicies(ctx)
	if err != nil {
		return nil, err
	}
	policies := make([]PolicyView, len(records))
	for i, record := range records {
		view := &policies[i]
		view.ID, view.Name = record.ID, record.Name
		if err := json.Unmarshal([]byte(record.SettingsJSON), &view.Settings); err != nil {
			return nil, err
		}
	}
	return &SitePolicyList{Policies: policies, Sites: sites, Parameters: performance.SiteParameters,
		RuleParameters: performance.RuleParameters, ResponseParameters: performance.ResponseParameters}, nil
}

// SaveSitePolicy validates and creates or updates a site performance policy.
func SaveSitePolicy(ctx context.Context, id uint, request PolicyRequest) (*PolicyView, error) {
	if request.Settings == nil {
		return nil, errInvalidPolicy
	}
	view, encoded, err := request.validated(performance.NormalizeSite)
	if err != nil {
		return nil, err
	}
	record := site.PerformancePolicy{ID: id, Name: view.Name, SettingsJSON: encoded}
	if err := site.SavePerformancePolicy(ctx, &record); err != nil {
		return nil, err
	}
	view.ID = record.ID
	return view, nil
}
