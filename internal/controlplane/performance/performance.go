// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package performance owns Edge performance policy persistence and node assignment rules.
package performance

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/performance/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

var (
	// ErrInvalidPerformancePolicyNodes indicates that at least one target is not a Pingora edge node.
	ErrInvalidPerformancePolicyNodes = store.ErrInvalidPerformancePolicyNodes
	// ErrInheritedPerformancePolicy protects the system policy from deletion and explicit assignment.
	ErrInheritedPerformancePolicy = store.ErrInheritedPerformancePolicy
)

// ListPolicies returns saved performance policies and eligible edge nodes.
func ListPolicies(ctx context.Context) ([]model.OpenFlarePerformancePolicy, []model.PerformancePolicyNode, error) {
	return store.ListPolicies(ctx)
}

// CreatePolicy creates a new performance policy record.
func CreatePolicy(ctx context.Context, policy *model.OpenFlarePerformancePolicy) error {
	return store.CreatePolicy(ctx, policy)
}

// UpdatePolicy modifies an existing performance policy record.
func UpdatePolicy(ctx context.Context, policy *model.OpenFlarePerformancePolicy) error {
	return store.UpdatePolicy(ctx, policy)
}

// EditSettings applies a transactional settings edit to one policy.
func EditSettings(ctx context.Context, id uint, edit func(string) (string, error)) error {
	return store.EditSettings(ctx, id, edit)
}

// DeletePolicy deletes a non-default policy and clears its node assignments.
func DeletePolicy(ctx context.Context, id uint) error {
	return store.DeletePolicy(ctx, id)
}

// AssignPolicy replaces node assignments for policy id atomically.
func AssignPolicy(ctx context.Context, id uint, nodeIDs []string) error {
	return store.AssignPolicy(ctx, id, nodeIDs)
}

// GetNodePolicy reads a node's effective performance policy JSON or the system default.
func GetNodePolicy(ctx context.Context, nodeID string) (string, error) {
	return store.GetNodePolicy(ctx, nodeID)
}
