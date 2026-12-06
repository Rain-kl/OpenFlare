// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/performance"
)

// PerformancePolicyBody defines create or full-update parameters for an Edge performance policy.
type PerformancePolicyBody struct {
	// Unique display name for the performance policy (1 to 100 characters).
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"100"`
	// Performance settings map keyed by parameter keys from openflare_performance_list.
	Settings map[string]any `json:"settings,omitempty" swaggertype:"object"`
}

// PerformanceAssignBody replaces the edge nodes assigned to a performance policy.
type PerformanceAssignBody struct {
	// Edge node registration identifiers (node_id values from openflare_node_list).
	NodeIDs []string `json:"node_ids" binding:"required"`
}

// PerformancePolicySaved confirms a created or updated performance policy.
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

// PerformancePolicyDeleted confirms removal of a non-default performance policy.
type PerformancePolicyDeleted struct {
	PolicyID string `json:"policy_id"`
	State    string `json:"state"`
}

func registerPerformanceBindings(handlers map[string]operationFunc) {
	handlers["openflare_performance_list"] = listPerformance
	handlers["openflare_performance_set"] = setPerformance
	handlers["openflare_performance_create"] = createPerformance
	handlers["openflare_performance_update"] = updatePerformance
	handlers["openflare_performance_assign"] = assignPerformance
	handlers["openflare_performance_delete"] = deletePerformance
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

// PerformanceWriteResult identifies the tuning value saved on the controller.
type PerformanceWriteResult struct {
	PolicyID string `json:"policy_id"`
	Key      string `json:"key"`
	Value    string `json:"value"`
	State    string `json:"state"`
}

// SetPerformanceBody updates one parameter.
type SetPerformanceBody struct {
	// Exact parameter key from openflare_performance_list, not a display label.
	Key string `json:"key" binding:"required" maxLength:"128"`
	// Text representation: a decimal integer within min/max, true/false for a boolean, or an exact choice. Follow the metadata returned by openflare_performance_list.
	Value string `json:"value" binding:"required" maxLength:"128"`
}

// @ID openflare_performance_list
// @Summary List OpenFlare Edge performance policies and parameter definitions
// @Description Read policy IDs, effective values, affected nodes, and parameter types, defaults, ranges or choices. Nodes without an explicit policy inherit the policy marked is_default.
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

// @ID openflare_performance_set
// @Summary Change one OpenFlare Edge performance policy parameter
// @Description Update exactly one parameter of an existing policy and preserve all others. Use openflare_performance_list to identify the policy, affected nodes, and valid values. Editing the default policy affects every unassigned OpenFlare Edge node. The result confirms controller storage, not node application.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param policy_id path string true "Performance policy record ID from openflare_performance_list"
// @Param body body SetPerformanceBody true "One parameter key and value"
// @Success 200 {object} OperationResponse{data=PerformanceWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"performance set","scope":"performance:write","effect":"write","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/performance/{policy_id}/parameter [patch]
func setPerformance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	value, err := performance.SetParameter(ctx, id, input["key"], input["value"])
	if performance.IsInvalidPolicy(err) {
		return nil, invalidArguments(err)
	}
	if err != nil {
		return nil, resourceFailure(ctx, "set performance parameter", err)
	}
	return PerformanceWriteResult{PolicyID: decimalID(id), Key: input["key"], Value: fmt.Sprint(value), State: savedState}, nil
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

// @ID openflare_performance_create
// @Summary Create a new OpenFlare Edge performance policy
// @Description Create a named performance policy with optional overrides over parameter defaults.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body PerformancePolicyBody true "Performance policy definition"
// @Success 200 {object} OperationResponse{data=PerformancePolicySaved}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"performance create","scope":"performance:write","effect":"write"}
// @Router /api/v1/automation/performance [post]
func createPerformance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body PerformancePolicyBody
	if err := decodeBodyFields("openflare_performance_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	settingsMap, err := mapPerformanceSettings(body.Settings)
	if err != nil {
		return nil, invalidArguments(err)
	}
	created, err := performance.SavePolicy(ctx, 0, performance.PolicyRequest{Name: body.Name, Settings: settingsMap})
	if err != nil {
		return nil, resourceFailure(ctx, "create performance policy", err)
	}
	return PerformancePolicySaved{
		Policy: PerformancePolicy{PolicyID: decimalID(created.ID), Name: created.Name, Default: created.IsDefault, Settings: created.Settings},
		State:  savedState,
	}, nil
}

// @ID openflare_performance_update
// @Summary Update an OpenFlare Edge performance policy
// @Description Replace the name and settings of an existing performance policy.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param policy_id path string true "Performance policy record ID from openflare_performance_list"
// @Param body body PerformancePolicyBody true "Updated performance policy definition"
// @Success 200 {object} OperationResponse{data=PerformancePolicySaved}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"performance update","scope":"performance:write","effect":"write","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/performance/{policy_id} [patch]
func updatePerformance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body PerformancePolicyBody
	if err := decodeBodyFields("openflare_performance_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	settingsMap, err := mapPerformanceSettings(body.Settings)
	if err != nil {
		return nil, invalidArguments(err)
	}
	updated, err := performance.SavePolicy(ctx, id, performance.PolicyRequest{Name: body.Name, Settings: settingsMap})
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

// @ID openflare_performance_delete
// @Summary Delete a non-default Edge performance policy
// @Description Delete a performance policy and revert assigned nodes to the default policy. The default policy cannot be deleted.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param policy_id path string true "Performance policy record ID from openflare_performance_list"
// @Success 200 {object} OperationResponse{data=PerformancePolicyDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"performance delete","scope":"performance:write","effect":"write","parameters":{"policy_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/performance/{policy_id} [delete]
func deletePerformance(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "policy_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := performance.DeletePolicy(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete performance policy", err)
	}
	return PerformancePolicyDeleted{PolicyID: decimalID(id), State: savedState}, nil
}
