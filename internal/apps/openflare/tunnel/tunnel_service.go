// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"net"
	"slices"
	"strings"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

// CreateTunnelService creates an L4 TCP/UDP exposed service under a tunnel.
func CreateTunnelService(ctx context.Context, tunnelID uint, input TunnelServiceInput) (*TunnelServiceView, error) {
	var svc *model.TunnelService
	if err := repository.WithTunnelPortLock(func() error {
		tun, err := repository.GetTunnelByID(ctx, tunnelID)
		if err != nil {
			return err
		}
		svc, err = buildTunnelServiceModel(ctx, nil, tun, input)
		if err != nil {
			return err
		}
		return repository.CreateTunnelService(ctx, svc)
	}); err != nil {
		return nil, err
	}
	cptunnel.ServiceConfigurationChanged(ctx, tunnelID)
	view := buildServiceView(ctx, svc)
	return &view, nil
}

// UpdateTunnelService modifies an L4 TCP/UDP exposed service under a tunnel.
func UpdateTunnelService(ctx context.Context, tunnelID uint, serviceID uint, input TunnelServiceInput) (*TunnelServiceView, error) {
	var svc *model.TunnelService
	if err := repository.WithTunnelPortLock(func() error {
		existing, err := repository.GetTunnelServiceByID(ctx, serviceID)
		if err != nil {
			return err
		}
		if existing.TunnelID != tunnelID {
			return newNotFoundError(errTunnelServiceNotFound)
		}
		tun, err := repository.GetTunnelByID(ctx, tunnelID)
		if err != nil {
			return err
		}
		svc, err = buildTunnelServiceModel(ctx, existing, tun, input)
		if err != nil {
			return err
		}
		return repository.UpdateTunnelServiceFields(ctx, svc,
			"name", "service_type", "edge_node_id", "listen_port", "target_addr", "enabled", "options_json",
		)
	}); err != nil {
		return nil, err
	}
	cptunnel.ServiceConfigurationChanged(ctx, tunnelID)
	view := buildServiceView(ctx, svc)
	return &view, nil
}

// DeleteTunnelService removes an L4 TCP/UDP exposed service.
func DeleteTunnelService(ctx context.Context, tunnelID uint, serviceID uint) error {
	existing, err := repository.GetTunnelServiceByID(ctx, serviceID)
	if err != nil {
		return err
	}
	if existing.TunnelID != tunnelID {
		return newNotFoundError(errTunnelServiceNotFound)
	}
	if err := repository.DeleteTunnelService(ctx, serviceID); err != nil {
		return err
	}
	cptunnel.ServiceConfigurationChanged(ctx, tunnelID)
	return nil
}

func buildTunnelServiceModel(ctx context.Context, target *model.TunnelService, tun *model.Tunnel, input TunnelServiceInput) (*model.TunnelService, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, newValidationError(errTunnelServiceNameRequired)
	}
	svcType := strings.ToLower(strings.TrimSpace(input.ServiceType))
	if svcType != model.TunnelTransportTCP && svcType != tunnelTransportUDP {
		return nil, newValidationError(errTunnelServiceTypeInvalid)
	}
	if input.ListenPort < 1 || input.ListenPort > 65535 {
		return nil, newValidationError(errTunnelServicePortConflict)
	}
	targetAddr := strings.TrimSpace(input.TargetAddr)
	if _, _, err := net.SplitHostPort(targetAddr); err != nil {
		return nil, newValidationError(errTunnelServiceAddrInvalid)
	}
	enabled := input.Enabled == nil || *input.Enabled
	excludeID := uint(0)
	if target != nil {
		excludeID = target.ID
	}
	if err := validateTunnelServiceTarget(ctx, tun, input, svcType, excludeID, enabled); err != nil {
		return nil, err
	}
	optionsJSON, err := encodeJSONObject(input.Options)
	if err != nil {
		return nil, newValidationError(errInvalidJSONPayload)
	}
	if target == nil {
		target = &model.TunnelService{TunnelID: tun.ID}
	}
	target.Name = name
	target.ServiceType = svcType
	target.EdgeNodeID = input.EdgeNodeID
	target.ListenPort = input.ListenPort
	target.TargetAddr = targetAddr
	target.Enabled = enabled
	target.OptionsJSON = optionsJSON
	return target, nil
}

func validateTunnelServiceTarget(ctx context.Context, tun *model.Tunnel, input TunnelServiceInput, svcType string, excludeID uint, enabled bool) error {
	if input.EdgeNodeID != 0 {
		return validateL4Edge(ctx, tun, input.EdgeNodeID, svcType, input.ListenPort, excludeID, enabled)
	}
	if enabled {
		return validateFloatingL4Port(ctx, tun, svcType, input.ListenPort, excludeID)
	}
	return nil
}

func buildServiceView(ctx context.Context, svc *model.TunnelService) TunnelServiceView {
	return TunnelServiceView{
		ID:          svc.ID,
		TunnelID:    svc.TunnelID,
		Name:        svc.Name,
		ServiceType: svc.ServiceType,
		EdgeNodeID:  svc.EdgeNodeID,
		ListenPort:  svc.ListenPort,
		TargetAddr:  svc.TargetAddr,
		Enabled:     svc.Enabled,
		Options:     decodeJSONObject(ctx, svc.OptionsJSON),
		CreatedAt:   svc.CreatedAt,
		UpdatedAt:   svc.UpdatedAt,
	}
}

func validateL4Edge(ctx context.Context, tun *model.Tunnel, nodeID uint, serviceType string, port int, excludeServiceID uint, checkConflicts bool) error {
	node, err := cpnode.GetNodeByID(ctx, nodeID)
	if err != nil {
		return err
	}
	if node.NodeType != tunnelEdgeNodeType || node.Engine != tunnelEdgeEngine || node.IsQuarantined() {
		return newValidationError(errTunnelRegionInvalid)
	}
	if !usableIngressAddress(node) {
		return newValidationError(errTunnelEdgeAddressInvalid)
	}
	if !isEdgeIngressReady(node, time.Now().UTC()) {
		return newValidationError(errTunnelEdgeNotListening)
	}
	if checkConflicts {
		if err := checkEdgeNodePortConflict(ctx, node, serviceType, port, excludeServiceID); err != nil {
			return err
		}
	}
	tags, err := cpnode.ListTagSummariesByNodeIDs(ctx, []string{node.NodeID})
	if err != nil {
		return err
	}
	if !edgeInTunnelRegion(tun, node, tags[node.NodeID]) {
		return newValidationError(errTunnelRegionInvalid)
	}
	return nil
}

func checkEdgeNodePortConflict(ctx context.Context, node *model.OpenFlareNode, serviceType string, port int, excludeServiceID uint) error {
	if edgeListenerPortConflicts(node, serviceType, port) {
		return newConflictError(errTunnelServicePortInUse)
	}
	matches, err := repository.ListEnabledOwnerTunnelServicesByPort(ctx, node.OwnerUserID, serviceType, port, excludeServiceID)
	if err != nil {
		return err
	}
	conflict, err := repository.EdgeHasRegionConflictWithServices(ctx, node.OwnerUserID, node, matches)
	if err != nil {
		return err
	}
	if conflict {
		return newConflictError(errTunnelServicePortInUse)
	}
	return nil
}

func validateFloatingL4Port(ctx context.Context, tun *model.Tunnel, serviceType string, port int, excludeServiceID uint) error {
	nodes, err := repository.ListOwnerEdgeNodes(ctx, tun.OwnerUserID)
	if err != nil {
		return err
	}
	nodeIDs := make([]string, 0, len(nodes))
	for i := range nodes {
		nodeIDs = append(nodeIDs, nodes[i].NodeID)
	}
	tags, err := cpnode.ListTagSummariesByNodeIDs(ctx, nodeIDs)
	if err != nil {
		return err
	}
	regionNodes := make(map[uint][]model.NodeTagSummary, len(nodes))
	for i := range nodes {
		node := &nodes[i]
		nodeTags := tags[node.NodeID]
		if !edgeInTunnelRegion(tun, node, nodeTags) {
			continue
		}
		regionNodes[node.ID] = nodeTags
		if edgeListenerPortConflicts(node, serviceType, port) {
			return newConflictError(errTunnelServicePortInUse)
		}
	}
	matches, err := repository.ListEnabledOwnerTunnelServicesByPort(ctx, tun.OwnerUserID, serviceType, port, excludeServiceID)
	if err != nil {
		return err
	}
	for _, other := range matches {
		if floatingOtherServiceConflicts(tun, other, regionNodes) {
			return newConflictError(errTunnelServicePortInUse)
		}
	}
	return nil
}

func floatingOtherServiceConflicts(tun *model.Tunnel, other repository.OwnerTunnelServicePortScope, regionNodes map[uint][]model.NodeTagSummary) bool {
	if other.TunnelID == tun.ID {
		return true
	}
	if other.EdgeNodeID != 0 {
		_, inRegion := regionNodes[other.EdgeNodeID]
		return inRegion
	}
	if other.TunnelRegionID == nil {
		return false
	}
	if *tun.RegionID == 0 || *other.TunnelRegionID == 0 || *tun.RegionID == *other.TunnelRegionID {
		return true
	}
	// Overlapping region tags: distinct regions collide if they share any owner Edge.
	for _, nodeTags := range regionNodes {
		if slices.ContainsFunc(nodeTags, func(tag model.NodeTagSummary) bool {
			return tag.Kind == model.NodeTagRegion && tag.TagID == *other.TunnelRegionID && tag.OwnerUserID == tun.OwnerUserID
		}) {
			return true
		}
	}
	return false
}

func edgeListenerPortConflicts(node *model.OpenFlareNode, serviceType string, port int) bool {
	if serviceType == model.TunnelTransportTCP && int(node.TunnelIngressPort) == port {
		return true
	}
	return serviceType == tunnelTransportUDP && node.OFCPeerListenPort != 0 && int(node.OFCPeerListenPort) == port
}

func normalizeCIDRList(input []string) ([]string, error) {
	seen := make(map[string]struct{}, len(input))
	out := make([]string, 0, len(input))
	for _, raw := range input {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		_, network, err := net.ParseCIDR(trimmed)
		if err != nil {
			return nil, newValidationError(errTunnelCIDRInvalid)
		}
		canonical := network.String()
		if _, ok := seen[canonical]; ok {
			continue
		}
		seen[canonical] = struct{}{}
		out = append(out, canonical)
	}
	return out, nil
}

func normalizeBlockedCIDRList(input []string) ([]string, error) {
	if input == nil {
		return []string{"169.254.169.254/32"}, nil
	}
	return normalizeCIDRList(input)
}
