// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tunnel"
)

// TunnelView aliases tunnel.TunnelView for Swagger documentation resolution.
type TunnelView = tunnel.TunnelView

// TunnelDetailView aliases tunnel.TunnelDetailView for Swagger documentation resolution.
type TunnelDetailView = tunnel.TunnelDetailView

// TunnelTopologyView aliases tunnel.TunnelTopologyView for Swagger documentation resolution.
type TunnelTopologyView = tunnel.TunnelTopologyView

// TunnelReleaseInfo aliases tunnel.TunnelReleaseInfo for Swagger documentation resolution.
type TunnelReleaseInfo = tunnel.TunnelReleaseInfo

// TunnelServiceView aliases tunnel.TunnelServiceView for Swagger documentation resolution.
type TunnelServiceView = tunnel.TunnelServiceView

// TunnelList wraps all logical tunnels.
type TunnelList struct {
	Results []TunnelView `json:"results"`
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

// TunnelBody defines create or update fields for a logical private-network tunnel.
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

// TunnelQuarantineBody carries an optional operator note for tunnel quarantine.
type TunnelQuarantineBody struct {
	// Operator-visible isolation reason recorded in tunnel status.
	Reason string `json:"reason,omitempty" maxLength:"255"`
}

// TunnelBinaryUpdateBody requests a connector binary update rollout.
type TunnelBinaryUpdateBody struct {
	// Target release channel: stable or preview.
	Channel string `json:"channel,omitempty" enums:"stable,preview"`
	// Specific tunnel release tag (for example tunnel-v1.0.0); omit for channel latest.
	Tag string `json:"tag,omitempty" maxLength:"64"`
}

// TunnelServiceBody configures an L4 TCP/UDP exposed service under a tunnel.
type TunnelServiceBody struct {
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
	handlers["openflare_tunnel_get"] = getTunnel
	handlers["openflare_tunnel_topology"] = getTunnelTopology
	handlers["openflare_tunnel_release"] = getTunnelRelease
	handlers["openflare_tunnel_create"] = createTunnel
	handlers["openflare_tunnel_update"] = updateTunnel
	handlers["openflare_tunnel_delete"] = deleteTunnel
	handlers["openflare_tunnel_quarantine"] = quarantineTunnel
	handlers["openflare_tunnel_unquarantine"] = unquarantineTunnel
	handlers["openflare_tunnel_update_binary"] = requestTunnelBinaryUpdate
	handlers["openflare_tunnel_revoke_connector"] = revokeTunnelConnector
	handlers["openflare_tunnel_service_create"] = createTunnelService
	handlers["openflare_tunnel_service_update"] = updateTunnelService
	handlers["openflare_tunnel_service_delete"] = deleteTunnelService
}

func mapTunnelInput(actor identity, body TunnelBody) (tunnel.TunnelInput, error) {
	var regionPtr *uint
	if strings.TrimSpace(body.RegionID) != "" {
		if strings.TrimSpace(body.RegionID) == "0" {
			zero := uint(0)
			regionPtr = &zero
		} else {
			parsed, err := recordID(map[string]string{"region_id": strings.TrimSpace(body.RegionID)}, "region_id")
			if err != nil {
				return tunnel.TunnelInput{}, err
			}
			regionPtr = &parsed
		}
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
// @Summary List private-network tunnels
// @Description List logical tunnels with connector counts, lease status, and bound route counts (credentials omitted).
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=TunnelList}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"tunnel list","scope":"tunnels:read","effect":"read"}
// @Router /api/v1/automation/tunnels [get]
func listTunnels(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	items, err := tunnel.ListTunnels(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list tunnels", err)
	}
	return TunnelList{Results: items}, nil
}

// @ID openflare_tunnel_get
// @Summary Get tunnel detail
// @Description Return metadata, active connectors, attachment leases, L4 services, and bound HTTP routes for a tunnel.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Success 200 {object} OperationResponse{data=TunnelDetailView}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"tunnel get","scope":"tunnels:read","effect":"read","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id} [get]
func getTunnel(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	detail, err := tunnel.GetTunnelDetail(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get tunnel", err)
	}
	return detail, nil
}

// @ID openflare_tunnel_topology
// @Summary Get global tunnel mesh topology
// @Description Return all logical tunnels, registered connectors, and active relay attachments.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=TunnelTopologyView}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"tunnel topology","scope":"tunnels:read","effect":"read"}
// @Router /api/v1/automation/tunnels/topology [get]
func getTunnelTopology(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	topology, err := tunnel.GetTopology(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "get tunnel topology", err)
	}
	return topology, nil
}

// @ID openflare_tunnel_release
// @Summary Check latest tunnel binary release
// @Description Fetch metadata for the latest published tunnel connector binary in the selected channel.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param channel query string false "Release channel: stable or preview" Enums(stable,preview) default(stable)
// @Success 200 {object} OperationResponse{data=TunnelReleaseInfo}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"tunnel release","scope":"tunnels:read","effect":"read"}
// @Router /api/v1/automation/tunnels/release [get]
func getTunnelRelease(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	info, err := tunnel.GetLatestTunnelRelease(ctx, strings.TrimSpace(input["channel"]))
	if err != nil {
		return nil, resourceFailure(ctx, "get tunnel release", err)
	}
	return info, nil
}

// @ID openflare_tunnel_create
// @Summary Create a logical private-network tunnel
// @Description Create a logical tunnel without returning deployment secrets (retrieve deployment tokens only from the web console).
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body TunnelBody true "Tunnel parameters"
// @Success 200 {object} OperationResponse{data=TunnelWriteResult}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"tunnel create","scope":"tunnels:write","effect":"write"}
// @Router /api/v1/automation/tunnels [post]
func createTunnel(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	var body TunnelBody
	if err := decodeBodyFields("openflare_tunnel_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	in, err := mapTunnelInput(actor, body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	deployView, err := tunnel.CreateTunnel(ctx, in)
	if err != nil {
		return nil, resourceFailure(ctx, "create tunnel", err)
	}
	return TunnelWriteResult{Tunnel: deployView.Tunnel, State: stateCreated}, nil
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

// @ID openflare_tunnel_quarantine
// @Summary Quarantine a logical tunnel
// @Description Immediately isolate a tunnel, revoke its active token, and disconnect live connectors.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Param body body TunnelQuarantineBody true "Optional quarantine reason"
// @Success 200 {object} OperationResponse{data=TunnelWriteResult}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"tunnel quarantine","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id}/quarantine [post]
func quarantineTunnel(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body TunnelQuarantineBody
	if err := decodeBodyFields("openflare_tunnel_quarantine", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	view, err := tunnel.QuarantineTunnel(ctx, id, body.Reason)
	if err != nil {
		return nil, resourceFailure(ctx, "quarantine tunnel", err)
	}
	return TunnelWriteResult{Tunnel: *view, State: "quarantined"}, nil
}

// @ID openflare_tunnel_unquarantine
// @Summary Unquarantine a logical tunnel
// @Description Clear quarantine status on a tunnel without returning newly rotated connector secrets.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Success 200 {object} OperationResponse{data=TunnelWriteResult}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"tunnel unquarantine","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id}/unquarantine [post]
func unquarantineTunnel(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	deployView, err := tunnel.UnquarantineTunnel(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "unquarantine tunnel", err)
	}
	return TunnelWriteResult{Tunnel: deployView.Tunnel, State: "unquarantined"}, nil
}

// @ID openflare_tunnel_update_binary
// @Summary Trigger tunnel connector binary update
// @Description Instruct connectors attached to a tunnel to download and apply a target binary release.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Param body body TunnelBinaryUpdateBody true "Binary release target"
// @Success 200 {object} OperationResponse{data=TunnelWriteResult}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"tunnel update-binary","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id}/update-binary [post]
func requestTunnelBinaryUpdate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body TunnelBinaryUpdateBody
	if err := decodeBodyFields("openflare_tunnel_update_binary", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	view, err := tunnel.RequestTunnelBinaryUpdate(ctx, id, tunnel.BinaryUpdateInput{
		Channel: strings.TrimSpace(body.Channel),
		Tag:     strings.TrimSpace(body.Tag),
	})
	if err != nil {
		return nil, resourceFailure(ctx, "request tunnel binary update", err)
	}
	return TunnelWriteResult{Tunnel: *view, State: "update_requested"}, nil
}

// @ID openflare_tunnel_revoke_connector
// @Summary Revoke a tunnel connector replica
// @Description Permanently revoke one connector replica by connector_id and clear its relay attachments.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Param connector_id path string true "Connector instance public identifier"
// @Success 200 {object} OperationResponse{data=TunnelDeleted}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"tunnel revoke-connector","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id}/connectors/{connector_id}/revoke [post]
func revokeTunnelConnector(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	connectorID := strings.TrimSpace(input["connector_id"])
	if err := tunnel.RevokeConnector(ctx, id, connectorID); err != nil {
		return nil, resourceFailure(ctx, "revoke tunnel connector", err)
	}
	return TunnelDeleted{TunnelID: decimalID(id), TargetID: connectorID, State: "revoked"}, nil
}

// @ID openflare_tunnel_service_create
// @Summary Create an L4 tunnel forwarding service
// @Description Expose a private TCP/UDP target port on an edge node through a tunnel.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Param body body TunnelServiceBody true "L4 service definition"
// @Success 200 {object} OperationResponse{data=TunnelServiceWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"tunnel service-create","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id}/services [post]
func createTunnelService(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	tunnelID, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body TunnelServiceBody
	if err := decodeBodyFields("openflare_tunnel_service_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	edgeNodeID, err := recordID(map[string]string{"edge_node_id": body.EdgeNodeID}, "edge_node_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := tunnel.CreateTunnelService(ctx, tunnelID, tunnel.TunnelServiceInput{
		Name:        body.Name,
		ServiceType: body.ServiceType,
		EdgeNodeID:  edgeNodeID,
		ListenPort:  body.ListenPort,
		TargetAddr:  body.TargetAddr,
		Enabled:     body.Enabled,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "create tunnel service", err)
	}
	return TunnelServiceWriteResult{Service: *view, State: stateCreated}, nil
}

// @ID openflare_tunnel_service_update
// @Summary Update an L4 tunnel forwarding service
// @Description Update ports, edge node, target address, or enabled state of an L4 tunnel service.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param tunnel_id path string true "Decimal tunnel record ID"
// @Param service_id path string true "Decimal L4 tunnel service ID"
// @Param body body TunnelServiceBody true "Updated L4 service definition"
// @Success 200 {object} OperationResponse{data=TunnelServiceWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"tunnel service-update","scope":"tunnels:write","effect":"write","parameters":{"tunnel_id":{"pattern":"^[1-9][0-9]{0,18}$"},"service_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/tunnels/{tunnel_id}/services/{service_id} [patch]
func updateTunnelService(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	tunnelID, err := recordID(input, "tunnel_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	serviceID, err := recordID(input, "service_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body TunnelServiceBody
	if err := decodeBodyFields("openflare_tunnel_service_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	edgeNodeID, err := recordID(map[string]string{"edge_node_id": body.EdgeNodeID}, "edge_node_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := tunnel.UpdateTunnelService(ctx, tunnelID, serviceID, tunnel.TunnelServiceInput{
		Name:        body.Name,
		ServiceType: body.ServiceType,
		EdgeNodeID:  edgeNodeID,
		ListenPort:  body.ListenPort,
		TargetAddr:  body.TargetAddr,
		Enabled:     body.Enabled,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "update tunnel service", err)
	}
	return TunnelServiceWriteResult{Service: *view, State: stateUpdated}, nil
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
