// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package networkquality

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// ListOpenFlareProbeTargets returns paginated managed probe targets matching filter criteria.
func ListOpenFlareProbeTargets(ctx context.Context, query model.ProbeTargetQuery) ([]*model.OpenFlareProbeTarget, int64, error) {
	return store.ListOpenFlareProbeTargets(ctx, query)
}

// ListEnabledOpenFlareProbeTargets lists all enabled probe targets for scheduler evaluation.
func ListEnabledOpenFlareProbeTargets(ctx context.Context) ([]*model.OpenFlareProbeTarget, error) {
	return store.ListEnabledOpenFlareProbeTargets(ctx)
}

// GetOpenFlareProbeTargetByID returns a single probe target by primary key.
func GetOpenFlareProbeTargetByID(ctx context.Context, id uint) (*model.OpenFlareProbeTarget, error) {
	return store.GetOpenFlareProbeTargetByID(ctx, id)
}

// GetOpenFlareProbeTargetByEndpoint finds a probe target matching (ip, probe_proto, port).
func GetOpenFlareProbeTargetByEndpoint(ctx context.Context, ip, proto string, port int) (*model.OpenFlareProbeTarget, error) {
	return store.GetOpenFlareProbeTargetByEndpoint(ctx, ip, proto, port)
}

// CreateOpenFlareProbeTarget inserts a validated active probe target.
func CreateOpenFlareProbeTarget(ctx context.Context, target *model.OpenFlareProbeTarget) error {
	return store.CreateOpenFlareProbeTarget(ctx, target)
}

// UpdateOpenFlareProbeTarget updates a managed probe target's metadata and scheduling state.
func UpdateOpenFlareProbeTarget(ctx context.Context, target *model.OpenFlareProbeTarget) error {
	return store.UpdateOpenFlareProbeTarget(ctx, target)
}

// DeleteOpenFlareProbeTarget deletes a probe target and its per-node state records inside a transaction.
func DeleteOpenFlareProbeTarget(ctx context.Context, targetID uint) error {
	return store.DeleteOpenFlareProbeTarget(ctx, targetID)
}

// ListOpenFlareProbeTargetStates loads per-node backoff and last-seen state rows filtered by optional node/target IDs.
func ListOpenFlareProbeTargetStates(ctx context.Context, nodeID string, targetIDs []uint) ([]*model.OpenFlareProbeTargetState, error) {
	return store.ListOpenFlareProbeTargetStates(ctx, nodeID, targetIDs)
}

// MarkOpenFlareProbeDispatched updates last_probed_at and in-flight cooldown next_probe_at for (node_id, target_id).
func MarkOpenFlareProbeDispatched(ctx context.Context, nodeID string, targetID uint, probedAt, nextProbeAt time.Time) error {
	return store.MarkOpenFlareProbeDispatched(ctx, nodeID, targetID, probedAt, nextProbeAt)
}

// RecordOpenFlareProbeTargetOutcome updates exponential backoff state on failure or resets failure count on success.
func RecordOpenFlareProbeTargetOutcome(
	ctx context.Context,
	targetID uint,
	nodeID string,
	ip string,
	proto string,
	port int,
	success bool,
	rttMs float64,
	errMsg string,
	now time.Time,
	baseBackoff time.Duration,
	maxBackoff time.Duration,
) error {
	return store.RecordOpenFlareProbeTargetOutcome(ctx, targetID, nodeID, ip, proto, port, success, rttMs, errMsg, now, baseBackoff, maxBackoff)
}
