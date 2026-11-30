// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Rain-kl/Wavelet/internal/infra/config"
	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/pkg/logger"
)

const (
	ofcTopologyKey        = "ofc-topology.v1"
	ofcTopologyCapability = ofcTopologyKey
	ofcTopologyMaxMembers = 1024
	ofcTopologyTick       = 5 * time.Second
	ofcTopologyWorkBudget = 150 * time.Millisecond
)

func adaptiveOFC(node *model.OpenFlareNode) bool {
	return config.Config.OFCAdaptiveTopology && config.Config.OFCProbeGroup == node.NetworkGroup &&
		ofcEligible(node) && node.OFCPeerPort != 0 && node.HasCapability(ofcTopologyCapability)
}

func refreshOFCTopology(ctx context.Context, node *model.OpenFlareNode) {
	if !adaptiveOFC(node) {
		return
	}
	ctx, cancel := context.WithTimeout(db.WithPrimaryReads(ctx), ofcTopologyWorkBudget)
	defer cancel()
	err := repository.RefreshOpenFlareOFCTopology(ctx, node.NetworkGroup, ofcTopologyTick, func(raw string) (string, error) {
		swaps, err := parseOFCSwaps(raw)
		if err != nil {
			return "", err
		}
		now := time.Now()
		since := now.Add(-ofcPeerLifetime)
		members, err := repository.ListOpenFlareOFCTopologyMembers(ctx, node.NetworkGroup, since, ofcTopologyMaxMembers+1)
		if err != nil {
			return "", err
		}
		if len(members) > ofcTopologyMaxMembers {
			return "", nil
		}
		snapshot := newOFCTopologySnapshot(members, since)
		next := snapshot.update(swaps, now)
		if len(next) == 0 {
			return "", nil
		}
		encoded, err := json.Marshal(next)
		return string(encoded), err
	})
	if err != nil {
		logger.WarnF(ctx, "refresh OFC topology for group %s: %v", node.NetworkGroup, err)
	}
}

func parseOFCSwaps(raw string) ([]ofcSwap, error) {
	if raw == "" {
		return nil, nil
	}
	var swaps []ofcSwap
	if err := json.Unmarshal([]byte(raw), &swaps); err != nil {
		return nil, err
	}
	if len(swaps) > ofcMaxSwaps {
		return nil, errors.New("too many OFC topology assignments")
	}
	return swaps, nil
}

func describeOFCTopology(ctx context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	if !adaptiveOFC(node) {
		return nil, nil
	}
	swaps, err := loadOFCSwaps(ctx, node.NetworkGroup)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, swap := range swaps {
		if !slices.Contains(swap.participants(), node.NodeID) || (!swap.Ready && !now.Before(swap.Expires)) {
			continue
		}
		view, err := ofcTopologyView(ctx, node, swap, now.Add(-ofcPeerLifetime))
		if err != nil || view == nil {
			return nil, err
		}
		resource, err := inlineResource(view, "")
		return map[string]configResource{ofcTopologyKey: resource}, err
	}
	return nil, nil
}

type ofcSwapSnapshotKey struct{}

type ofcSwapSnapshot struct {
	group string
	swaps []ofcSwap
}

// Neighbor authorization and the routing graph in a manifest use one plan.
func withOFCSwapSnapshot(ctx context.Context, node *model.OpenFlareNode) context.Context {
	if !adaptiveOFC(node) {
		return ctx
	}
	swaps, err := loadOFCSwaps(ctx, node.NetworkGroup)
	if err != nil {
		logger.WarnF(ctx, "load OFC topology for node %s: %v", node.NodeID, err)
	}
	return context.WithValue(ctx, ofcSwapSnapshotKey{}, ofcSwapSnapshot{group: node.NetworkGroup, swaps: swaps})
}

func loadOFCSwaps(ctx context.Context, group string) ([]ofcSwap, error) {
	if snapshot, ok := ctx.Value(ofcSwapSnapshotKey{}).(ofcSwapSnapshot); ok && snapshot.group == group {
		return snapshot.swaps, nil
	}
	raw, err := repository.OpenFlareOFCTopology(ctx, group)
	if err != nil {
		return nil, err
	}
	return parseOFCSwaps(raw)
}

func ofcTopologyView(ctx context.Context, node *model.OpenFlareNode, swap ofcSwap, since time.Time) (*protocol.OFCTopologyDirectory, error) {
	participants, err := repository.ListOpenFlareOFCTopologyParticipants(ctx, node.NetworkGroup, since, swap.participants())
	if err != nil {
		return nil, err
	}
	if len(participants) != len(swap.participants()) {
		return nil, nil
	}
	var addition *protocol.OFCNeighbor
	for _, member := range participants {
		if !isPublicNodeIP(member.IP) || !member.HasCapability(ofcTopologyCapability) {
			return nil, nil
		}
		if member.NodeID == swap.Link.other(node.NodeID) {
			neighbor := ofcNeighbor(member)
			addition = &neighbor
		}
	}
	if !swap.Ready && addition == nil {
		return nil, nil
	}
	neighbors, err := listOFCNeighbors(ctx, node, since)
	if err != nil {
		return nil, err
	}
	view := &protocol.OFCTopologyDirectory{Neighbors: neighbors}
	if !swap.Ready {
		view.Staging = addition
		return view, nil
	}
	for _, retired := range swap.Retire {
		old := retired.other(node.NodeID)
		if old != "" {
			view.Neighbors = slices.DeleteFunc(view.Neighbors, func(neighbor protocol.OFCNeighbor) bool { return neighbor.NodeID == old })
			view.DrainLink = retired.Session
		}
	}
	if addition != nil && !slices.ContainsFunc(view.Neighbors, func(neighbor protocol.OFCNeighbor) bool { return neighbor.NodeID == addition.NodeID }) {
		if len(view.Neighbors) >= maxOFCLinks {
			return nil, nil
		}
		view.Neighbors = append(view.Neighbors, *addition)
	}
	return view, nil
}
