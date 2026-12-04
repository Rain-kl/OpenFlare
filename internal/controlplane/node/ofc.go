// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package node

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// OFCNeighborsPerSide is the degree allowance on each side of an ordered OFC member.
const OFCNeighborsPerSide = store.OFCNeighborsPerSide

// GetOFCPolicy reads the OFC routing policy through the system configuration cache.
func GetOFCPolicy(ctx context.Context) (model.OFCPolicy, error) {
	var policy model.OFCPolicy
	config, err := settings.GetSystemConfigByKey(db.WithPrimaryReads(ctx), model.ConfigKeyOFCPolicy)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return policy, nil
	}
	if err != nil {
		return policy, err
	}
	if err := json.Unmarshal([]byte(config.Value), &policy); err != nil {
		return model.OFCPolicy{}, err
	}
	return policy, nil
}

// ClaimOFCArchiveSeed grants one background seed attempt per group and immutable deployment.
func ClaimOFCArchiveSeed(ctx context.Context, group string, deploymentID uint, lifetime time.Duration) (bool, error) {
	return store.ClaimOFCArchiveSeed(ctx, group, deploymentID, lifetime)
}

// OFCTopology reads the shared OFC plan for an owner graph.
func OFCTopology(ctx context.Context, group string) (string, error) {
	return store.OFCTopology(ctx, group)
}

// RefreshOFCTopology rate-limits and updates the shared OFC plan across controllers.
func RefreshOFCTopology(ctx context.Context, group string, interval time.Duration, update func(string) (string, error)) error {
	return store.RefreshOFCTopology(ctx, group, interval, update)
}

// ListOFCTopologyMembers reads one bounded OFC planning snapshot.
func ListOFCTopologyMembers(ctx context.Context, scope model.OFCScope, since time.Time, limit int) ([]model.OpenFlareNode, error) {
	return store.ListOFCTopologyMembers(ctx, scope, since, limit)
}

// ListOFCTopologyParticipants revalidates OFC participants before delivery.
func ListOFCTopologyParticipants(ctx context.Context, scope model.OFCScope, since time.Time, ids []string) ([]model.OpenFlareNode, error) {
	return store.ListOFCTopologyParticipants(ctx, scope, since, ids)
}

// ListOFCNeighbors returns the live members on either side of a node's ID.
func ListOFCNeighbors(ctx context.Context, node *model.OpenFlareNode, since time.Time) ([]model.OpenFlareNode, error) {
	return store.ListOFCNeighbors(ctx, node, since)
}

// ListOFCGraphWindow includes the nearest OFC members reachable within two hops.
func ListOFCGraphWindow(ctx context.Context, node *model.OpenFlareNode, since time.Time) ([]model.OpenFlareNode, error) {
	return store.ListOFCGraphWindow(ctx, node, since)
}

// ListOFCGraphNeighbors includes link reports for a remote first-hop OFC neighbor.
func ListOFCGraphNeighbors(ctx context.Context, node *model.OpenFlareNode, since time.Time) ([]model.OpenFlareNode, error) {
	return store.ListOFCGraphNeighbors(ctx, node, since)
}

// ListOFCThreeHopWindow bounds candidates for extended OFC graph construction.
func ListOFCThreeHopWindow(ctx context.Context, node *model.OpenFlareNode, since time.Time, radius int) ([]model.OpenFlareNode, error) {
	return store.ListOFCThreeHopWindow(ctx, node, since, radius)
}

// ListOFCProbeWindow includes each candidate and its own candidate window.
func ListOFCProbeWindow(ctx context.Context, node *model.OpenFlareNode, since time.Time, candidateRadius int) ([]model.OpenFlareNode, error) {
	return store.ListOFCProbeWindow(ctx, node, since, candidateRadius)
}

// ListOFCFillCandidates returns the bounded live candidate list for an OFC scope.
func ListOFCFillCandidates(ctx context.Context, scope model.OFCScope, since time.Time) ([]model.OpenFlareNode, error) {
	return store.ListOFCFillCandidates(ctx, scope, since)
}
