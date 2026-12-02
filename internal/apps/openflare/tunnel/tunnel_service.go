// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

// CreateTunnelService creates an L4 TCP/UDP exposed service under a tunnel.
func CreateTunnelService(ctx context.Context, tunnelID uint, input TunnelServiceInput) (*TunnelServiceView, error) {
	tun, err := repository.GetTunnelByID(ctx, tunnelID)
	if err != nil {
		return nil, err
	}
	svc, err := buildTunnelServiceModel(ctx, nil, tun, input)
	if err != nil {
		return nil, err
	}
	if err := repository.CreateTunnelService(ctx, svc); err != nil {
		return nil, err
	}
	bumpTunnelAndNotify(ctx, tunnelID)
	view := buildServiceView(ctx, svc)
	return &view, nil
}

// UpdateTunnelService modifies an L4 TCP/UDP exposed service under a tunnel.
func UpdateTunnelService(ctx context.Context, tunnelID uint, serviceID uint, input TunnelServiceInput) (*TunnelServiceView, error) {
	existing, err := repository.GetTunnelServiceByID(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if existing.TunnelID != tunnelID {
		return nil, newNotFoundError(errTunnelServiceNotFound)
	}
	tun, err := repository.GetTunnelByID(ctx, tunnelID)
	if err != nil {
		return nil, err
	}
	svc, err := buildTunnelServiceModel(ctx, existing, tun, input)
	if err != nil {
		return nil, err
	}
	if err := repository.UpdateTunnelServiceFields(ctx, svc,
		"name", "service_type", "relay_id", "edge_node_id", "listen_port", "target_addr", "enabled", "options_json",
	); err != nil {
		return nil, err
	}
	bumpTunnelAndNotify(ctx, tunnelID)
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
	bumpTunnelAndNotify(ctx, tunnelID)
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
	target.RelayID = input.RelayID
	target.EdgeNodeID = input.EdgeNodeID
	target.ListenPort = input.ListenPort
	target.TargetAddr = targetAddr
	target.Enabled = enabled
	target.OptionsJSON = optionsJSON
	return target, nil
}

func validateTunnelServiceTarget(ctx context.Context, tun *model.Tunnel, input TunnelServiceInput, svcType string, excludeID uint, enabled bool) error {
	if tun.RegionID != nil && input.RelayID != 0 && input.EdgeNodeID == 0 {
		return newValidationError(errTunnelRegionL4MigrationRequired)
	}
	if input.EdgeNodeID != 0 {
		if err := validateL4Edge(ctx, tun, input.EdgeNodeID, svcType, input.ListenPort, excludeID, enabled); err != nil {
			return err
		}
	} else if enabled && input.RelayID == 0 && tun.RegionID != nil {
		if err := validateFloatingL4Port(ctx, tun, svcType, input.ListenPort, excludeID); err != nil {
			return err
		}
	}
	if input.RelayID != 0 {
		if _, err := repository.GetTunnelRelayByID(ctx, input.RelayID); err != nil {
			return newNotFoundError(errRelayNotFound)
		}
	}
	return nil
}

func buildServiceView(ctx context.Context, svc *model.TunnelService) TunnelServiceView {
	return TunnelServiceView{
		ID:          svc.ID,
		TunnelID:    svc.TunnelID,
		Name:        svc.Name,
		ServiceType: svc.ServiceType,
		RelayID:     svc.RelayID,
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
	node, err := repository.GetOpenFlareNodeByID(ctx, nodeID)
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
		if err := checkEdgeNodePortConflict(ctx, tun, node, serviceType, port, excludeServiceID); err != nil {
			return err
		}
	}
	if tun.RegionID == nil {
		// An existing Tunnel can prepare a replacement endpoint before it switches regions.
		if tun.OwnerUserID != 0 && node.OwnerUserID != tun.OwnerUserID {
			return newValidationError(errTunnelRegionInvalid)
		}
		return nil
	}
	tags, err := repository.ListNodeTagSummariesByNodeIDs(ctx, []string{node.NodeID})
	if err != nil {
		return err
	}
	if !edgeInTunnelRegion(tun, node, tags[node.NodeID]) {
		return newValidationError(errTunnelRegionInvalid)
	}
	return nil
}

func checkEdgeNodePortConflict(ctx context.Context, tun *model.Tunnel, node *model.OpenFlareNode, serviceType string, port int, excludeServiceID uint) error {
	if edgeListenerPortConflicts(node, serviceType, port) {
		return newConflictError(errTunnelServicePortInUse)
	}
	services, err := repository.ListTunnelServices(ctx, 0, 0)
	if err != nil {
		return err
	}
	var nodeTags []model.NodeTagSummary
	loadedTags := false
	for _, other := range services {
		if !other.Enabled || other.ID == excludeServiceID || other.ServiceType != serviceType || other.ListenPort != port {
			continue
		}
		if other.EdgeNodeID == node.ID {
			return newConflictError(errTunnelServicePortInUse)
		}
		if other.EdgeNodeID != 0 || other.RelayID != 0 {
			continue
		}
		if other.TunnelID == tun.ID {
			return newConflictError(errTunnelServicePortInUse)
		}
		otherTun, err := repository.GetTunnelByID(ctx, other.TunnelID)
		if err != nil || !otherTun.Enabled || otherTun.IsQuarantined() || otherTun.RegionID == nil {
			continue
		}
		if !loadedTags {
			tagsByNode, err := repository.ListNodeTagSummariesByNodeIDs(ctx, []string{node.NodeID})
			if err != nil {
				return err
			}
			nodeTags = tagsByNode[node.NodeID]
			loadedTags = true
		}
		if edgeInTunnelRegion(otherTun, node, nodeTags) {
			return newConflictError(errTunnelServicePortInUse)
		}
	}
	return nil
}

func validateFloatingL4Port(ctx context.Context, tun *model.Tunnel, serviceType string, port int, excludeServiceID uint) error {
	nodes, tags, err := listeningTunnelEdges(ctx, tun.OwnerUserID, time.Now().UTC())
	if err != nil {
		return err
	}
	regionNodeIDs := make(map[uint]struct{}, len(nodes))
	for i := range nodes {
		node := &nodes[i]
		if !edgeInTunnelRegion(tun, node, tags[node.NodeID]) {
			continue
		}
		regionNodeIDs[node.ID] = struct{}{}
		if edgeListenerPortConflicts(node, serviceType, port) {
			return newConflictError(errTunnelServicePortInUse)
		}
	}
	services, err := repository.ListTunnelServices(ctx, 0, 0)
	if err != nil {
		return err
	}
	for _, other := range services {
		if !other.Enabled || other.ID == excludeServiceID || other.ServiceType != serviceType || other.ListenPort != port {
			continue
		}
		if floatingOtherServiceConflicts(ctx, tun, &other, regionNodeIDs) {
			return newConflictError(errTunnelServicePortInUse)
		}
	}
	return nil
}

func floatingOtherServiceConflicts(ctx context.Context, tun *model.Tunnel, other *model.TunnelService, regionNodeIDs map[uint]struct{}) bool {
	if other.TunnelID == tun.ID {
		return true
	}
	if other.EdgeNodeID != 0 {
		_, inRegion := regionNodeIDs[other.EdgeNodeID]
		return inRegion
	}
	if other.RelayID != 0 {
		return false
	}
	otherTun, err := repository.GetTunnelByID(ctx, other.TunnelID)
	if err != nil || !otherTun.Enabled || otherTun.IsQuarantined() || otherTun.RegionID == nil || otherTun.OwnerUserID != tun.OwnerUserID {
		return false
	}
	return *tun.RegionID == 0 || *otherTun.RegionID == 0 || *tun.RegionID == *otherTun.RegionID
}

func edgeListenerPortConflicts(node *model.OpenFlareNode, serviceType string, port int) bool {
	if serviceType == model.TunnelTransportTCP && int(node.TunnelIngressPort) == port {
		return true
	}
	return serviceType == tunnelTransportUDP && node.OFCPeerListenPort != 0 && int(node.OFCPeerListenPort) == port
}

func normalizePreferredTransport(raw string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(raw))
	if t == "" {
		return model.TunnelTransportAuto, nil
	}
	if t != model.TunnelTransportAuto && !slices.Contains(validTunnelTransports, t) {
		return "", newValidationError(errTunnelTransportInvalid)
	}
	return t, nil
}

func normalizeFallbackTransports(input []string) ([]string, error) {
	if len(input) == 0 {
		return []string{model.TunnelTransportNoise, model.TunnelTransportWebSocket, model.TunnelTransportTCP}, nil
	}
	return normalizeRelayTransports(input)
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
