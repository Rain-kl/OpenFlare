// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"slices"
	"sync"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

var tunnelPortMu sync.Mutex

// WithTunnelPortLock serializes L4 service and Edge ingress port conflict validation and writes.
func WithTunnelPortLock(fn func() error) error {
	tunnelPortMu.Lock()
	defer tunnelPortMu.Unlock()
	return fn()
}

// EdgeTunnelService includes the tunnel identity needed to authorize the L4 stream.
type EdgeTunnelService = store.EdgeTunnelService

// OwnerTunnelServicePortScope summarizes one enabled L4 binding for port conflict checks.
type OwnerTunnelServicePortScope = store.OwnerTunnelServicePortScope

// ListEdgeAuthorizedTunnelAttachments returns current grants in the Edge's region scope.
func ListEdgeAuthorizedTunnelAttachments(ctx context.Context, node *model.OpenFlareNode, now time.Time) ([]model.TunnelAttachment, error) {
	return store.ListEdgeAuthorizedTunnelAttachments(ctx, node, now)
}

// ListEdgeTunnelServices returns L4 ports assigned to this Edge or to attached tunnels in region scope.
func ListEdgeTunnelServices(ctx context.Context, node *model.OpenFlareNode, attached []uint) ([]EdgeTunnelService, error) {
	return store.ListEdgeTunnelServices(ctx, node, attached)
}

// ListEnabledOwnerTunnelServicesByPort returns enabled L4 services on active tunnels scoped to owner, protocol, and port.
func ListEnabledOwnerTunnelServicesByPort(ctx context.Context, ownerID uint64, serviceType string, port int, excludeID uint) ([]OwnerTunnelServicePortScope, error) {
	return store.ListEnabledOwnerTunnelServicesByPort(ctx, ownerID, serviceType, port, excludeID)
}

// EdgeHasRegionConflictWithServices reports whether node is bound or reached by any scoped floating service.
func EdgeHasRegionConflictWithServices(ctx context.Context, ownerID uint64, node *model.OpenFlareNode, services []OwnerTunnelServicePortScope) (bool, error) {
	var nodeTags []model.NodeTagSummary
	loadedTags := false
	for _, svc := range services {
		if svc.EdgeNodeID == node.ID {
			return true, nil
		}
		if svc.EdgeNodeID != 0 || svc.TunnelRegionID == nil {
			continue
		}
		if *svc.TunnelRegionID == 0 {
			return true, nil
		}
		if !loadedTags {
			tagsByNode, err := cpnode.ListTagSummariesByNodeIDs(ctx, []string{node.NodeID})
			if err != nil {
				return false, err
			}
			nodeTags = tagsByNode[node.NodeID]
			loadedTags = true
		}
		if slices.ContainsFunc(nodeTags, func(tag model.NodeTagSummary) bool {
			return tag.Kind == model.NodeTagRegion && tag.TagID == *svc.TunnelRegionID && tag.OwnerUserID == ownerID
		}) {
			return true, nil
		}
	}
	return false, nil
}

// IngressAvailable checks whether a new Edge can reserve its default ingress listener port.
func IngressAvailable(ctx context.Context, ownerID uint64, nodeID string, id uint, port uint16) (bool, error) {
	if ownerID == 0 {
		return true, nil
	}
	services, err := store.ListEnabledOwnerTunnelServicesByPort(ctx, ownerID, model.TunnelTransportTCP, int(port), 0)
	if err != nil {
		return false, err
	}
	node := &model.OpenFlareNode{ID: id, OwnerUserID: ownerID, NodeID: nodeID}
	conflict, err := EdgeHasRegionConflictWithServices(ctx, ownerID, node, services)
	return err == nil && !conflict, err
}
