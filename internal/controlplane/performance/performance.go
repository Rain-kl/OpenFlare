// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package performance owns Edge performance policy persistence and node assignment rules.
package performance

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/performance/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

var (
	// ErrInvalidPerformancePolicyNodes indicates that at least one target is not a Pingora edge node.
	ErrInvalidPerformancePolicyNodes = node.ErrInvalidPerformancePolicyNodes
	// ErrInheritedPerformancePolicy protects the system policy from deletion and explicit assignment.
	ErrInheritedPerformancePolicy = store.ErrInheritedPerformancePolicy
)

// Policy is a named collection of Edge performance parameters.
type Policy = store.Policy

// ListPolicies returns saved performance policies and eligible edge nodes.
func ListPolicies(ctx context.Context) ([]Policy, []node.PerformanceAssignment, error) {
	var policies []Policy
	var assignments []node.PerformanceAssignment
	err := db.WithinReadSnapshot(ctx, func(txCtx context.Context) error {
		var err error
		policies, err = store.ListPolicies(txCtx)
		if err != nil {
			return err
		}
		assignments, err = node.ListPerformanceAssignments(txCtx)
		return err
	})
	return policies, assignments, err
}

// CreatePolicy creates a new performance policy record.
func CreatePolicy(ctx context.Context, policy *Policy) error {
	return store.CreatePolicy(ctx, policy)
}

// UpdatePolicy modifies an existing performance policy record.
func UpdatePolicy(ctx context.Context, policy *Policy) error {
	return store.UpdatePolicy(ctx, policy)
}

// EditSettings applies a transactional settings edit to one policy.
func EditSettings(ctx context.Context, id uint, edit func(string) (string, error)) error {
	return store.EditSettings(ctx, id, edit)
}

// DeletePolicy deletes a non-default policy and clears its node assignments.
func DeletePolicy(ctx context.Context, id uint) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if err := store.DeletePolicy(txCtx, id); err != nil {
			return err
		}
		return node.SetPerformanceAssignments(txCtx, id, nil)
	})
}

// AssignPolicy replaces node assignments for policy id atomically.
func AssignPolicy(ctx context.Context, id uint, nodeIDs []string) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if err := store.LockAssignablePolicy(txCtx, id); err != nil {
			return err
		}
		return node.SetPerformanceAssignments(txCtx, id, nodeIDs)
	})
}

// GetNodePolicy reads a node's effective performance policy JSON or the system default.
func GetNodePolicy(ctx context.Context, nodeID string) (string, error) {
	var settings string
	err := db.WithinReadSnapshot(ctx, func(txCtx context.Context) error {
		policyID, err := node.GetPerformanceAssignment(txCtx, nodeID)
		if err != nil {
			return err
		}
		settings, err = store.GetSettings(txCtx, policyID)
		return err
	})
	return settings, err
}
