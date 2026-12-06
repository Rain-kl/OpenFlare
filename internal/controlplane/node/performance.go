// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
)

// PerformanceAssignment is an eligible Edge's current performance policy selection.
type PerformanceAssignment = store.PerformanceAssignment // @name model.PerformancePolicyNode

// ErrInvalidPerformancePolicyNodes indicates that a selected node is ineligible.
var ErrInvalidPerformancePolicyNodes = store.ErrInvalidPerformancePolicyNodes

// ListPerformanceAssignments returns Edge assignments in display order.
func ListPerformanceAssignments(ctx context.Context) ([]PerformanceAssignment, error) {
	return store.ListPerformanceAssignments(ctx)
}

// SetPerformanceAssignments replaces the assignments for one policy.
func SetPerformanceAssignments(ctx context.Context, policyID uint, nodeIDs []string) error {
	return store.SetPerformanceAssignments(ctx, policyID, nodeIDs)
}

// GetPerformanceAssignment loads the selected policy ID for an eligible Edge.
func GetPerformanceAssignment(ctx context.Context, nodeID string) (*uint, error) {
	return store.GetPerformanceAssignment(ctx, nodeID)
}
