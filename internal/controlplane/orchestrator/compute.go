// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package orchestrator coordinates cross-domain control-plane mutations that span multiple module boundaries.
package orchestrator

import (
	"context"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
)

// DeleteComputeProject removes an unbound Compute project while holding project write lock and checking site route references.
func DeleteComputeProject(ctx context.Context, ownerID uint64, projectID uint) error {
	return cpcompute.DeleteProjectWithRefCheck(ctx, ownerID, projectID, cpsite.CountRoutesByComputeProject)
}
