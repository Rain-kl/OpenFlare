// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/performance"
)

// PerformanceUpdateBody defines partial or full updates for an Edge performance policy.
type PerformanceUpdateBody struct {
	// Updated display name (1 to 100 characters); omit to keep existing name.
	Name *string `json:"name,omitempty" minLength:"1" maxLength:"100"`
	// Partial or complete parameter map keyed by keys from openflare_performance_list; omitted keys retain current values.
	Settings map[string]any `json:"settings,omitempty" swaggertype:"object"`
}

// PerformanceAssignBody replaces the edge nodes assigned to a performance policy.
type PerformanceAssignBody struct {
	// Edge node registration identifiers (node_id values from openflare_node_list).
	NodeIDs []string `json:"node_ids" binding:"required"`
}

// PerformancePolicySaved confirms an updated performance policy.
type PerformancePolicySaved struct {
	Policy PerformancePolicy `json:"policy"`
	State  string            `json:"state"`
}

// PerformancePolicyAssigned confirms node assignment updates for a performance policy.
type PerformancePolicyAssigned struct {
	PolicyID string   `json:"policy_id"`
	NodeIDs  []string `json:"node_ids"`
	State    string   `json:"state"`
}

func registerPerformanceBindings(handlers map[string]operationFunc) {
	handlers["openflare_performance_list"] = listPerformance
	handlers["openflare_performance_update"] = updatePerformance
	handlers["openflare_performance_assign"] = assignPerformance
}

// PerformancePolicy identifies a saved policy and its effective values.
type PerformancePolicy struct {
	PolicyID string         `json:"policy_id"`
	Name     string         `json:"name"`
	Default  bool           `json:"is_default"`
	Settings map[string]any `json:"settings" swaggertype:"object"`
}

// PerformanceNode describes the policy assignment of an eligible edge node.
type PerformanceNode struct {
	NodeID   string `json:"node_id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	PolicyID string `json:"policy_id,omitempty"`
}

// PerformanceParameter describes the permitted values of one tuning key.
type PerformanceParameter struct {
	Key          string   `json:"key"`
	Group        string   `json:"group"`
	ValueType    string   `json:"value_type"`
	DefaultValue string   `json:"default_value"`
	Min          *int     `json:"min,omitempty"`
	Max          *int     `json:"max,omitempty"`
	Choices      []string `json:"choices,omitempty"`
}

// PerformanceList contains policies, assigned nodes, and parameter definitions.
type PerformanceList struct {
	Policies   []PerformancePolicy    `json:"policies"`
	Nodes      []PerformanceNode      `json:"nodes"`
	Parameters []PerformanceParameter `json:"parameters"`
}

// @ID openflare_performance_list
// @Summary List OpenFlare Edge performance policies, nodes, and parameter constraints
// @Description Return existing performance policies, node assignments, and allowed tuning parameters before updating a policy.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=PerformanceList}
// @Failure 401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"performance list","scope":"performance:read","effect":"read"}
// @Router /api/v1/automation/performance [get]
func listPerformance(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	items, err := performance.ListPolicies(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "list performance policies", err)
	}
	result := PerformanceList{Policies: make([]PerformancePolicy, 0, len(items.Policies)), Nodes: make([]PerformanceNode, 0, len(items.Nodes)), Parameters: make([]PerformanceParameter, 0, len(items.Parameters))}
	for _, item := range items.Policies {
		result.Policies = append(result.Policies, PerformancePolicy{PolicyID: decimalID(item.ID), Name: item.Name, Default: item.IsDefault, Settings: item.Settings})
	}
	for _, item := range items.Nodes {
		row := PerformanceNode{NodeID: item.NodeID, Name: item.Name, Status: item.Status}
		if item.PolicyID != nil {
			row.PolicyID = decimalID(*item.PolicyID)
		}
		result.Nodes = append(result.Nodes, row)
	}
	for _, item := range items.Parameters {
		valueType := "string"
		switch item.Default.(type) {
		case int:
			valueType = "integer"
		case bool:
			valueType = "boolean"
		}
		result.Parameters = append(result.Parameters, PerformanceParameter{Key: item.Key, Group: item.Group, ValueType: valueType, DefaultValue: fmt.Sprint(item.Default), Min: item.Min, Max: item.Max, Choices: item.Choices})
	}
	return result, nil
}

func mapPerformanceSettings(settings map[string]any) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(settings))
	for k, v := range settings {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		out[k] = raw
	}
	return out, nil
}

// @ID openflare_performance_update
// @Summary Partially update an OpenFlare Edge performance policy
// @Description Rename or override any subset of performance parameters on an existing policy while preserving omitted parameters. Editing the default policy affects every unassigned OpenFlare Edge node.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param policy_id path string true "Performance policy record ID from openflare_performance_list"
// @Param body body PerformanceUpdateBody true "Partial performance policy update"
// @Success 200 {object} OperationResponse{data=PerformancePolicySaved}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"performance update","scope":"performance:write","effect":"write","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/performance/{policy_id} [patch]
func updatePerformance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body PerformanceUpdateBody
	if err := decodeBodyFields("openflare_performance_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	if body.Name == nil && len(body.Settings) == 0 {
		return nil, invalidArguments(errors.New("name or settings must be provided"))
	}
	list, err := performance.ListPolicies(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "load performance policy", err)
	}
	var target *performance.PolicyView
	for i := range list.Policies {
		if list.Policies[i].ID == id {
			target = &list.Policies[i]
			break
		}
	}
	if target == nil {
		return nil, &operationError{http.StatusNotFound, errCodeNotFound, "Performance policy not found."}
	}
	name := target.Name
	if body.Name != nil {
		name = *body.Name
	}
	merged := maps.Clone(target.Settings)
	if merged == nil {
		merged = make(map[string]any, len(body.Settings))
	}
	for k, v := range body.Settings {
		merged[k] = v
	}
	settingsMap, err := mapPerformanceSettings(merged)
	if err != nil {
		return nil, invalidArguments(err)
	}
	updated, err := performance.SavePolicy(ctx, id, performance.PolicyRequest{Name: name, Settings: settingsMap})
	if performance.IsInvalidPolicy(err) {
		return nil, invalidArguments(err)
	}
	if err != nil {
		return nil, resourceFailure(ctx, "update performance policy", err)
	}
	return PerformancePolicySaved{
		Policy: PerformancePolicy{PolicyID: decimalID(updated.ID), Name: updated.Name, Default: updated.IsDefault, Settings: updated.Settings},
		State:  savedState,
	}, nil
}

// @ID openflare_performance_assign
// @Summary Assign an Edge performance policy to edge nodes
// @Description Replace the set of edge nodes explicitly bound to a non-default performance policy.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param policy_id path string true "Performance policy record ID from openflare_performance_list"
// @Param body body PerformanceAssignBody true "Selected edge node IDs"
// @Success 200 {object} OperationResponse{data=PerformancePolicyAssigned}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"performance assign","scope":"performance:write","effect":"write","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"},"node_ids":{"minItems":0,"maxItems":1000}}}
// @Router /api/v1/automation/performance/{policy_id}/assign [post]
func assignPerformance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body PerformanceAssignBody
	if err := decodeBodyFields("openflare_performance_assign", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	if err := performance.AssignPolicy(ctx, id, body.NodeIDs); err != nil {
		return nil, resourceFailure(ctx, "assign performance policy", err)
	}
	return PerformancePolicyAssigned{PolicyID: decimalID(id), NodeIDs: body.NodeIDs, State: savedState}, nil
}
