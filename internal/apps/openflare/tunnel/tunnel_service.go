// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"net"
	"slices"
	"strings"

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
	if svcType != model.TunnelTransportTCP && svcType != "udp" {
		return nil, newValidationError(errTunnelServiceTypeInvalid)
	}
	if input.ListenPort < 1 || input.ListenPort > 65535 {
		return nil, newValidationError(errTunnelServicePortConflict)
	}
	targetAddr := strings.TrimSpace(input.TargetAddr)
	if _, _, err := net.SplitHostPort(targetAddr); err != nil {
		return nil, newValidationError(errTunnelServiceAddrInvalid)
	}
	if tun.RegionID != nil && input.RelayID != 0 && input.EdgeNodeID == 0 {
		return nil, newValidationError(errTunnelRegionL4MigrationRequired)
	}
	if input.EdgeNodeID != 0 {
		if err := validateL4Edge(ctx, tun, input.EdgeNodeID, svcType, input.ListenPort); err != nil {
			return nil, err
		}
	}
	if input.RelayID != 0 {
		if _, err := repository.GetTunnelRelayByID(ctx, input.RelayID); err != nil {
			return nil, newNotFoundError(errRelayNotFound)
		}
	}
	optionsJSON, err := encodeJSONObject(input.Options)
	if err != nil {
		return nil, newValidationError(errInvalidJSONPayload)
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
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

func validateL4Edge(ctx context.Context, tun *model.Tunnel, nodeID uint, serviceType string, port int) error {
	node, err := repository.GetOpenFlareNodeByID(ctx, nodeID)
	if err != nil {
		return err
	}
	if node.NodeType != tunnelEdgeNodeType || node.IsQuarantined() || node.TunnelIngressPort == 0 ||
		(serviceType == model.TunnelTransportTCP && int(node.TunnelIngressPort) == port) {
		return newValidationError(errTunnelRegionInvalid)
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
