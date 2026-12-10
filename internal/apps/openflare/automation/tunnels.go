// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tunnel"
)

const (
	tunnelActionQuarantine      = "quarantine"
	tunnelActionUpdateBinary    = "update_binary"
	tunnelActionRevokeConnector = "revoke_connector"
)

// TunnelView aliases tunnel.TunnelView for Swagger documentation resolution.
type TunnelView = tunnel.TunnelView

// TunnelDetailView aliases tunnel.TunnelDetailView for Swagger documentation resolution.
type TunnelDetailView = tunnel.TunnelDetailView

// TunnelTopologyView aliases tunnel.TunnelTopologyView for Swagger documentation resolution.
type TunnelTopologyView = tunnel.TunnelTopologyView

// TunnelServiceView aliases tunnel.TunnelServiceView for Swagger documentation resolution.
type TunnelServiceView = tunnel.TunnelServiceView

// TunnelList wraps logical tunnels with optional single-tunnel detail or global topology.
type TunnelList struct {
	Results  []TunnelView        `json:"results"`
	Detail   *TunnelDetailView   `json:"detail,omitempty"`
	Topology *TunnelTopologyView `json:"topology,omitempty"`
}

// TunnelWriteResult returns the saved tunnel state without deployment tokens.
type TunnelWriteResult struct {
	Tunnel TunnelView `json:"tunnel"`
	State  string     `json:"state"`
}

// TunnelDeleted confirms deletion of a logical tunnel or child resource.
type TunnelDeleted struct {
	TunnelID string `json:"tunnel_id"`
	TargetID string `json:"target_id,omitempty"`
	State    string `json:"state"`
}

// TunnelServiceWriteResult confirms a saved L4 tunnel service.
type TunnelServiceWriteResult struct {
	Service TunnelServiceView `json:"service"`
	State   string            `json:"state"`
}

// TunnelBody defines update fields for a logical private-network tunnel.
type TunnelBody struct {
	// Execution region record ID (defaults to main region 0).
	RegionID string `json:"region_id,omitempty" pattern:"^(0|[1-9][0-9]{0,18})$"`
	// Display name for the tunnel.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Optional tunnel description.
	Description string `json:"description,omitempty" maxLength:"500"`
	// Number of active HA relays (1 to 10; 0 uses default).
	HARelayCount int `json:"ha_relay_count,omitempty" minimum:"0" maximum:"10"`
	// Optional outbound SOCKS5/HTTP proxy URL used by connector nodes.
	ClientProxyURL string `json:"client_proxy_url,omitempty" maxLength:"512"`
	// Allowed destination CIDRs/hosts enforced by connectors.
	AllowedTargetCIDRs []string `json:"allowed_target_cidrs,omitempty"`
	// Blocked destination CIDRs/hosts enforced by connectors.
	BlockedTargetCIDRs []string `json:"blocked_target_cidrs,omitempty"`
	// Maximum concurrent connector replicas allowed (0 means unlimited).
	MaxConnectors int `json:"max_connectors,omitempty" minimum:"0"`
	// Enable or disable tunnel traffic forwarding (defaults to true).
	Enabled *bool `json:"enabled,omitempty"`
	// Enable automatic connector binary updates.
	AutoUpdateEnabled bool `json:"auto_update_enabled,omitempty"`
	// Binary update release channel: stable or preview.
	UpdateChannel string `json:"update_channel,omitempty" enums:"stable,preview"`
	// Target connector release tag when pinning updates.
	UpdateTag string `json:"update_tag,omitempty" maxLength:"64"`
}

// TunnelControlBody performs quarantine, binary update, or connector revocation on a tunnel.
type TunnelControlBody struct {
	// Control action: quarantine, update_binary, or revoke_connector.
	Action string `json:"action" binding:"required" enums:"quarantine,update_binary,revoke_connector"`
	// Operator-visible isolation reason when action is quarantine.
	Reason string `json:"reason,omitempty" maxLength:"255"`
	// Target release channel when action is update_binary: stable or preview.
	Channel string `json:"channel,omitempty" enums:"stable,preview"`
	// Specific tunnel release tag when action is update_binary.
	Tag string `json:"tag,omitempty" maxLength:"64"`
	// Connector instance public identifier when action is revoke_connector.
	ConnectorID string `json:"connector_id,omitempty" maxLength:"128"`
}

// TunnelControlResult reports the outcome of a tunnel control operation.
type TunnelControlResult struct {
	Tunnel   *TunnelView `json:"tunnel,omitempty"`
	TunnelID string      `json:"tunnel_id"`
	TargetID string      `json:"target_id,omitempty"`
	State    string      `json:"state"`
}

// TunnelServiceSaveBody creates or updates an L4 TCP/UDP exposed service under a tunnel.
type TunnelServiceSaveBody struct {
	// Optional decimal L4 service ID; omit to create or supply to update an existing service.
	ServiceID string `json:"service_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Service display name.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Transport protocol: tcp or udp.
	ServiceType string `json:"service_type" binding:"required" enums:"tcp,udp"`
	// Edge node record ID where the public port is exposed.
	EdgeNodeID string `json:"edge_node_id" binding:"required" pattern:"^[1-9][0-9]{0,18}$"`
	// Public listener port on the selected edge node (1-65535).
	ListenPort int `json:"listen_port" binding:"required" minimum:"1" maximum:"65535"`
	// Private target host:port reachable from the tunnel connector.
	TargetAddr string `json:"target_addr" binding:"required" minLength:"1" maxLength:"255"`
	// Enable or disable this L4 service (defaults to true).
	Enabled *bool `json:"enabled,omitempty"`
}

func registerTunnelBindings(handlers map[string]operationFunc) {
	handlers["openflare_tunnel_list"] = listTunnels
	handlers["openflare_tunnel_update"] = updateTunnel
	handlers["openflare_tunnel_delete"] = deleteTunnel
	handlers["openflare_tunnel_control"] = controlTunnel
	handlers["openflare_tunnel_service_save"] = saveTunnelService
	handlers["openflare_tunnel_service_delete"] = deleteTunnelService
}

func mapTunnelInput(actor identity, body TunnelBody) (tunnel.TunnelInput, error) {
	var regionPtr *uint
	trimmedRegion := strings.TrimSpace(body.RegionID)
	if trimmedRegion == "0" {
		zero := uint(0)
		regionPtr = &zero
	} else if trimmedRegion != "" {
		parsed, err := parseBodyID(trimmedRegion, "region_id")
		if err != nil {
			return tunnel.TunnelInput{}, err
		}
		regionPtr = &parsed
	}
	in := tunnel.TunnelInput{
		RegionID:           regionPtr,
		Name:               body.Name,
		Description:        body.Description,
		HARelayCount:       body.HARelayCount,
		ClientProxyURL:     body.ClientProxyURL,
		AllowedTargetCIDRs: body.AllowedTargetCIDRs,
		BlockedTargetCIDRs: body.BlockedTargetCIDRs,
		MaxConnectors:      body.MaxConnectors,
		Enabled:            body.Enabled,
		AutoUpdateEnabled:  body.AutoUpdateEnabled,
		UpdateChannel:      body.UpdateChannel,
		UpdateTag:          body.UpdateTag,
	}
	in.SetOwner(actor.userID)
	return in, nil
}

// @ID openflare_tunnel_list
// @Summary List private-network tunnels, inspect one tunnel, or fetch mesh topology
// @Description List logical tunnels (credentials omitted), optionally pass tunnel_id for connectors/leases/L4 services/routes, or set include_topology=true for global relay attachments.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id query string false "Optional decimal tunnel record ID for detailed connectors and services"
// @Param include_topology query boolean false "Include global tunnel mesh topology when listing" default(false)
// @Success 200 {object} OperationResponse{data=TunnelList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"tunnel list","scope":"tunnels:read","effect":"read","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels [get]
func listTunnels(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	tunnelPtr, err := optionalRecordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if tunnelPtr != nil {
		detail, err := tunnel.GetTunnelDetail(ctx, *tunnelPtr)
		if err != nil {
			return nil, resourceFailure(ctx, "get tunnel", err)
		}
		return TunnelList{Results: []TunnelView{detail.Tunnel}, Detail: detail}, nil
	}
	items, err := tunnel.ListTunnels(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list tunnels", err)
	}
	out := TunnelList{Results: items}
	if input["include_topology"] == boolTrueString {
		topology, err := tunnel.GetTopology(ctx)
		if err != nil {
			return nil, resourceFailure(ctx, "get tunnel topology", err)
		}
		out.Topology = topology
	}
	return out, nil
}

// @ID openflare_tunnel_update
// @Summary Update a logical private-network tunnel
// @Description Update tunnel configuration, increment config_revision, and notify connected connectors.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Param body body TunnelBody true "Updated tunnel parameters"
// @Success 200 {object} OperationResponse{data=TunnelWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"tunnel update","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id} [patch]
func updateTunnel(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body TunnelBody
	if err := decodeBodyFields("openflare_tunnel_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	in, err := mapTunnelInput(actor, body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := tunnel.UpdateTunnel(ctx, id, in)
	if err != nil {
		return nil, resourceFailure(ctx, "update tunnel", err)
	}
	return TunnelWriteResult{Tunnel: *view, State: stateUpdated}, nil
}

// @ID openflare_tunnel_delete
// @Summary Delete a logical private-network tunnel
// @Description Delete an unreferenced tunnel and its connector leases.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Success 200 {object} OperationResponse{data=TunnelDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"tunnel delete","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id} [delete]
func deleteTunnel(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := tunnel.DeleteTunnel(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete tunnel", err)
	}
	return TunnelDeleted{TunnelID: decimalID(id), State: stateDeleted}, nil
}

// @ID openflare_tunnel_control
// @Summary Control a tunnel: quarantine, update connector binary, or revoke connector
// @Description Execute an immediate lifecycle action on a logical tunnel: quarantine (isolate & disconnect), update_binary (push connector upgrade), or revoke_connector (permanently revoke connector_id).
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Param body body TunnelControlBody true "Tunnel control action"
// @Success 200 {object} OperationResponse{data=TunnelControlResult}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"tunnel control","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id}/control [post]
func controlTunnel(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body TunnelControlBody
	if err := decodeBodyFields("openflare_tunnel_control", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	switch body.Action {
	case tunnelActionQuarantine:
		view, err := tunnel.QuarantineTunnel(ctx, id, body.Reason)
		if err != nil {
			return nil, resourceFailure(ctx, "quarantine tunnel", err)
		}
		return TunnelControlResult{Tunnel: view, TunnelID: decimalID(id), State: "quarantined"}, nil
	case tunnelActionUpdateBinary:
		view, err := tunnel.RequestTunnelBinaryUpdate(ctx, id, tunnel.BinaryUpdateInput{
			Channel: strings.TrimSpace(body.Channel),
			Tag:     strings.TrimSpace(body.Tag),
		})
		if err != nil {
			return nil, resourceFailure(ctx, "request tunnel binary update", err)
		}
		return TunnelControlResult{Tunnel: view, TunnelID: decimalID(id), State: "update_requested"}, nil
	case tunnelActionRevokeConnector:
		connectorID := strings.TrimSpace(body.ConnectorID)
		if connectorID == "" {
			return nil, invalidArguments(errors.New("connector_id is required for revoke_connector"))
		}
		if err := tunnel.RevokeConnector(ctx, id, connectorID); err != nil {
			return nil, resourceFailure(ctx, "revoke tunnel connector", err)
		}
		return TunnelControlResult{TunnelID: decimalID(id), TargetID: connectorID, State: "revoked"}, nil
	default:
		return nil, invalidArguments(errors.New("action must be quarantine, update_binary, or revoke_connector"))
	}
}

// @ID openflare_tunnel_service_save
// @Summary Create or update an L4 tunnel forwarding service
// @Description Expose a private TCP/UDP target port on an edge node through a tunnel, or pass service_id to update an existing L4 service.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Param body body TunnelServiceSaveBody true "L4 service definition"
// @Success 200 {object} OperationResponse{data=TunnelServiceWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"tunnel service-save","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id}/services [post]
func saveTunnelService(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	tunnelID, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body TunnelServiceSaveBody
	if err := decodeBodyFields("openflare_tunnel_service_save", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	edgeNodeID, err := parseBodyID(body.EdgeNodeID, "edge_node_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	svcInput := tunnel.TunnelServiceInput{
		Name:        body.Name,
		ServiceType: body.ServiceType,
		EdgeNodeID:  edgeNodeID,
		ListenPort:  body.ListenPort,
		TargetAddr:  body.TargetAddr,
		Enabled:     body.Enabled,
	}
	if body.ServiceID != "" {
		serviceID, err := parseBodyID(body.ServiceID, "service_id")
		if err != nil {
			return nil, invalidArguments(err)
		}
		view, err := tunnel.UpdateTunnelService(ctx, tunnelID, serviceID, svcInput)
		if err != nil {
			return nil, resourceFailure(ctx, "update tunnel service", err)
		}
		return TunnelServiceWriteResult{Service: *view, State: stateUpdated}, nil
	}
	view, err := tunnel.CreateTunnelService(ctx, tunnelID, svcInput)
	if err != nil {
		return nil, resourceFailure(ctx, "create tunnel service", err)
	}
	return TunnelServiceWriteResult{Service: *view, State: stateCreated}, nil
}

// @ID openflare_tunnel_service_delete
// @Summary Delete an L4 tunnel forwarding service
// @Description Remove an L4 TCP/UDP exposed service from a tunnel.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Param service_id path string true "Decimal L4 tunnel service ID"
// @Success 200 {object} OperationResponse{data=TunnelDeleted}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"tunnel service-delete","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"},"service_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id}/services/{service_id} [delete]
func deleteTunnelService(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	tunnelID, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	serviceID, err := recordID(input, "service_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := tunnel.DeleteTunnelService(ctx, tunnelID, serviceID); err != nil {
		return nil, resourceFailure(ctx, "delete tunnel service", err)
	}
	return TunnelDeleted{TunnelID: decimalID(tunnelID), TargetID: decimalID(serviceID), State: stateDeleted}, nil
}
