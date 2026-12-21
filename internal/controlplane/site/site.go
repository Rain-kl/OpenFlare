// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package site owns site zones, domains, proxy routes, and upstream binding queries.
package site

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/site/internal/store"
)

// ComputeBinding identifies an enabled site binding to a Compute project and execution region.
type ComputeBinding struct {
	ProjectID uint
	RegionID  uint
}

// ListEnabledComputeBindings returns enabled site bindings for the requested Compute projects.
func ListEnabledComputeBindings(ctx context.Context, projectIDs []uint) ([]ComputeBinding, error) {
	rows, err := store.ListEnabledComputeBindings(ctx, projectIDs)
	if err != nil {
		return nil, err
	}
	out := make([]ComputeBinding, 0, len(rows))
	for _, row := range rows {
		out = append(out, ComputeBinding{ProjectID: row.ProjectID, RegionID: row.RegionID})
	}
	return out, nil
}

// CountRoutesByComputeProject counts site routes referencing projectID inside the active transaction.
func CountRoutesByComputeProject(ctx context.Context, projectID uint) (int64, error) {
	return store.CountRoutesByComputeProject(ctx, projectID)
}

// CountRoutesByPagesProject counts routes that prevent removing a Pages project.
func CountRoutesByPagesProject(ctx context.Context, projectID uint) (int64, error) {
	return store.CountRoutesByPagesProject(ctx, projectID)
}

// CountRoutesByTunnelID counts proxy routes referencing tunnelID.
func CountRoutesByTunnelID(ctx context.Context, tunnelID uint) (int64, error) {
	return store.CountRoutesByTunnelID(ctx, tunnelID)
}

// SnapshotRoute provides the route and domain binding inputs for site compilation.
type SnapshotRoute = store.SnapshotRoute

// ListSnapshotRoutes lists enabled routes with their domain bindings.
func ListSnapshotRoutes(ctx context.Context) ([]SnapshotRoute, error) {
	return store.ListSnapshotRoutes(ctx)
}

// DeleteUnlinkedDomain deletes an unbound domain belonging to zoneID.
func DeleteUnlinkedDomain(ctx context.Context, zoneID, domainID uint) (bool, error) {
	return store.DeleteUnlinkedDomain(ctx, zoneID, domainID)
}

// DomainNames returns current hostnames for the requested site domain IDs.
func DomainNames(ctx context.Context, domainIDs []uint) (map[uint]string, error) {
	return store.DomainNames(ctx, domainIDs)
}

// PerformancePolicy contains only the settings explicitly overridden by a site policy.
type PerformancePolicy = store.PerformancePolicy

// PerformanceAssignment pairs a site route with its assigned performance policy ID.
type PerformanceAssignment = store.PerformanceAssignment

// ErrInvalidSites indicates missing, invalid, or duplicate site identifiers in a policy assignment.
var ErrInvalidSites = store.ErrInvalidSites

// ListPerformancePolicies reads all site performance policies and route assignments.
func ListPerformancePolicies(ctx context.Context) ([]PerformancePolicy, []PerformanceAssignment, error) {
	return store.ListPerformancePolicies(ctx)
}

// SavePerformancePolicy creates or updates a site performance policy.
func SavePerformancePolicy(ctx context.Context, policy *PerformancePolicy) error {
	return store.SavePerformancePolicy(ctx, policy)
}

// AssignPerformancePolicy binds the specified site routes to a performance policy (or clears them when id is 0).
func AssignPerformancePolicy(ctx context.Context, id uint, siteIDs []uint) error {
	return store.AssignPerformancePolicy(ctx, id, siteIDs)
}

// DeletePerformancePolicy removes a performance policy and resets all routes referencing it.
func DeletePerformancePolicy(ctx context.Context, id uint) error {
	return store.DeletePerformancePolicy(ctx, id)
}
