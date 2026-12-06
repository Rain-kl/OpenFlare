// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
)

const (
	defaultRuntimeLogDurationSeconds = 2
	maxRuntimeLogDurationSeconds     = 10
	defaultRuntimeLogMaxLines        = 50
	maxRuntimeLogMaxLines            = 200
)

// NodeTagBindingInput binds a node routing tag by tag_id or slug.
type NodeTagBindingInput struct {
	// Existing tag record ID.
	TagID string `json:"tag_id,omitempty"`
	// Tag slug alternative when tag_id is omitted.
	Slug string `json:"slug,omitempty" maxLength:"64"`
	// Optional node-level weight override in [0.01, 100] as a decimal string.
	WeightOverride string `json:"weight_override,omitempty" maxLength:"16"`
}

// NodeWriteBody defines create or update fields for a node without exposing credentials.
type NodeWriteBody struct {
	// Node display name.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Node type: edge_node or compute_node (defaults to edge_node).
	NodeType string `json:"node_type,omitempty" enums:"edge_node,compute_node"`
	// Optional IPv4 or IPv6 address.
	IP string `json:"ip,omitempty" maxLength:"64"`
	// Lock the configured IP against automatic heartbeat overwrites.
	IPManualOverride *bool `json:"ip_manual_override,omitempty"`
	// Enable automatic agent updates.
	AutoUpdateEnabled bool `json:"auto_update_enabled,omitempty"`
	// Optional OFC peer listen port for edge_node.
	OFCPeerListenPort *int `json:"ofc_peer_listen_port,omitempty" minimum:"1" maximum:"65535"`
	// Human-readable location name.
	GeoName string `json:"geo_name,omitempty" maxLength:"128"`
	// Geographic latitude in [-90, 90] as a decimal string.
	GeoLatitude string `json:"geo_latitude,omitempty" maxLength:"32"`
	// Geographic longitude in [-180, 180] as a decimal string.
	GeoLongitude string `json:"geo_longitude,omitempty" maxLength:"32"`
	// Lock geographic coordinates against GeoIP overwrites.
	GeoManualOverride bool `json:"geo_manual_override,omitempty"`
	// Advertised bandwidth capacity in Mbps (>= 0).
	CapacityBandwidthMbps int `json:"capacity_bandwidth_mbps,omitempty" minimum:"0"`
	// Advertised connection capacity (>= 0).
	CapacityConnections int `json:"capacity_connections,omitempty" minimum:"0"`
	// Routing weight (>= 0).
	CapacityWeight int `json:"capacity_weight,omitempty" minimum:"0"`
	// Routing and region tag bindings.
	Tags []NodeTagBindingInput `json:"tags,omitempty"`
}

// NodeQuarantineBody configures node quarantine options.
type NodeQuarantineBody struct {
	// Operator reason for quarantining the node.
	Reason string `json:"reason,omitempty" maxLength:"255"`
	// Whether to rotate and revoke ACME certificates recently delivered to this node.
	RotateACMECerts bool `json:"rotate_acme_certs,omitempty"`
}

// NodeAgentUpdateBody requests an agent self-update on a node.
type NodeAgentUpdateBody struct {
	// Release channel: stable or preview.
	Channel string `json:"channel,omitempty" enums:"stable,preview"`
	// Optional explicit release tag name.
	TagName string `json:"tag_name,omitempty" maxLength:"64"`
}

// NodeWriteResult confirms a node mutation without returning node credentials.
type NodeWriteResult struct {
	Node  NodeSummary `json:"node"`
	State string      `json:"state"`
}

// NodeQuarantineOutput reports the quarantined node and any rotated certificates.
type NodeQuarantineOutput struct {
	Node                  NodeSummary `json:"node"`
	RotatedCertificateIDs []string    `json:"rotated_certificate_ids"`
	DNSSwitchedGroups     []string    `json:"dns_switched_groups"`
	DNSUnbackedGroups     []string    `json:"dns_unbacked_groups"`
	State                 string      `json:"state"`
}

// NodeDeleted confirms deletion of a node record.
type NodeDeleted struct {
	NodeRecordID string `json:"node_record_id"`
	State        string `json:"state"`
}

// NodeCertificateDeliveries wraps certificate delivery records for one node.
type NodeCertificateDeliveries struct {
	NodeRecordID string                         `json:"node_record_id"`
	Deliveries   []node.CertificateDeliveryView `json:"deliveries"`
}

// NodeHealthCleanupOutput reports how many health events were removed for a node.
type NodeHealthCleanupOutput struct {
	NodeRecordID string `json:"node_record_id"`
	DeletedCount int64  `json:"deleted_count"`
	State        string `json:"state"`
}

// NodeRuntimeLogsSnapshot captures a bounded window of live node runtime logs.
type NodeRuntimeLogsSnapshot struct {
	NodeRecordID string   `json:"node_record_id"`
	NodeID       string   `json:"node_id"`
	Lines        []string `json:"lines"`
	Truncated    bool     `json:"truncated"`
	TimedOut     bool     `json:"timed_out"`
}

// NodeTagSummary describes a routing or region tag.
type NodeTagSummary struct {
	TagID         string    `json:"tag_id"`
	Kind          string    `json:"kind"`
	Name          string    `json:"name"`
	Slug          string    `json:"slug"`
	Color         string    `json:"color"`
	Description   string    `json:"description"`
	DefaultWeight float64   `json:"default_weight"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// NodeTagList wraps node routing and region tags.
type NodeTagList struct {
	Results []NodeTagSummary `json:"results"`
}

// NodeTagBody defines fields for creating or updating a node tag.
type NodeTagBody struct {
	// Tag kind: ordinary or region (immutable after creation; defaults to ordinary).
	Kind string `json:"kind,omitempty" enums:"ordinary,region"`
	// Display name (1 to 64 characters).
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"64"`
	// Lowercase alphanumeric/hyphen slug.
	Slug string `json:"slug" binding:"required" minLength:"1" maxLength:"64"`
	// Tailwind palette color name (defaults to blue).
	Color string `json:"color,omitempty" maxLength:"32"`
	// Optional description.
	Description string `json:"description,omitempty" maxLength:"255"`
	// Default routing weight in [0.01, 100] as a decimal string.
	DefaultWeight string `json:"default_weight,omitempty" maxLength:"16"`
}

// NodeTagWriteResult confirms a saved node tag.
type NodeTagWriteResult struct {
	Tag   NodeTagSummary `json:"tag"`
	State string         `json:"state"`
}

// NodeTagDeleted confirms removal of a node tag.
type NodeTagDeleted struct {
	TagID string `json:"tag_id"`
	State string `json:"state"`
}

func registerNodeBindings(handlers map[string]operationFunc) {
	handlers["openflare_node_create"] = createNode
	handlers["openflare_node_update"] = updateNode
	handlers["openflare_node_delete"] = deleteNode
	handlers["openflare_node_quarantine"] = quarantineNode
	handlers["openflare_node_unquarantine"] = unquarantineNode
	handlers["openflare_node_force_sync"] = forceSyncNode
	handlers["openflare_node_edge_restart"] = restartEdgeNode
	handlers["openflare_node_agent_release"] = getNodeAgentRelease
	handlers["openflare_node_agent_update"] = updateNodeAgent
	handlers["openflare_node_cert_deliveries"] = listNodeCertDeliveries
	handlers["openflare_node_cleanup_health"] = cleanupNodeHealth
	handlers["openflare_node_runtime_logs"] = snapshotNodeRuntimeLogs
	handlers["openflare_node_tag_list"] = listNodeTags
	handlers["openflare_node_tag_create"] = createNodeTag
	handlers["openflare_node_tag_update"] = updateNodeTag
	handlers["openflare_node_tag_delete"] = deleteNodeTag
}

func mapNodeWriteInput(actor identity, body NodeWriteBody) (node.Input, error) {
	out := node.Input{
		OwnerUserID:           actor.userID,
		Name:                  body.Name,
		NodeType:              body.NodeType,
		IP:                    body.IP,
		IPManualOverride:      body.IPManualOverride,
		AutoUpdateEnabled:     body.AutoUpdateEnabled,
		GeoName:               body.GeoName,
		GeoManualOverride:     body.GeoManualOverride,
		CapacityBandwidthMbps: body.CapacityBandwidthMbps,
		CapacityConnections:   body.CapacityConnections,
		CapacityWeight:        body.CapacityWeight,
	}
	if body.OFCPeerListenPort != nil {
		rawPort := *body.OFCPeerListenPort
		if rawPort < 1 || rawPort > math.MaxUint16 {
			return out, errors.New("ofc_peer_listen_port must be between 1 and 65535")
		}
		port := uint16(rawPort)
		out.OFCPeerListenPort = &port
	}
	if body.GeoLatitude != "" {
		val, err := strconv.ParseFloat(body.GeoLatitude, 64)
		if err != nil {
			return out, err
		}
		out.GeoLatitude = &val
	}
	if body.GeoLongitude != "" {
		val, err := strconv.ParseFloat(body.GeoLongitude, 64)
		if err != nil {
			return out, err
		}
		out.GeoLongitude = &val
	}
	for _, item := range body.Tags {
		binding := node.TagBindingInput{Slug: item.Slug}
		if item.TagID != "" {
			parsed, err := strconv.ParseUint(item.TagID, 10, 63)
			if err != nil || parsed == 0 {
				return out, errors.New("tag_id must be a positive decimal record ID")
			}
			binding.TagID = uint(parsed)
		}
		if item.WeightOverride != "" {
			w, err := strconv.ParseFloat(item.WeightOverride, 64)
			if err != nil {
				return out, err
			}
			binding.WeightOverride = &w
		}
		out.Tags = append(out.Tags, binding)
	}
	return out, nil
}

func summarizeNodeTag(view *node.TagView) NodeTagSummary {
	return NodeTagSummary{
		TagID: decimalID(view.ID), Kind: view.Kind, Name: view.Name, Slug: view.Slug,
		Color: view.Color, Description: view.Description, DefaultWeight: view.DefaultWeight,
		CreatedAt: view.CreatedAt, UpdatedAt: view.UpdatedAt,
	}
}

func nodeSummaryWithDesired(ctx context.Context, view *node.View) NodeSummary {
	summary := summarizeNode(view)
	if view.NodeType == edgeNodeType {
		if active, err := publication.ActiveSiteMetadata(ctx); err == nil {
			summary.DesiredVersion = active.Version
		}
	}
	return summary
}

// @ID openflare_node_create
// @Summary Create a new node record
// @Description Register an edge or compute node record on the controller without returning node access credentials. View deployment tokens in the web console.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body NodeWriteBody true "Node settings"
// @Success 200 {object} OperationResponse{data=NodeWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node create","scope":"nodes:write","effect":"write"}
// @Router /api/v1/automation/nodes [post]
func createNode(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	var body NodeWriteBody
	if err := decodeBodyFields("openflare_node_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	req, err := mapNodeWriteInput(actor, body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	created, err := node.CreateNode(ctx, req)
	if err != nil {
		return nil, resourceFailure(ctx, "create node", err)
	}
	return NodeWriteResult{Node: nodeSummaryWithDesired(ctx, created), State: savedState}, nil
}

// @ID openflare_node_update
// @Summary Update an existing node record
// @Description Replace node metadata, capacity, IP/Geo overrides, and routing tags. Pass node_record_id from openflare_node_list.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Param body body NodeWriteBody true "Updated node settings"
// @Success 200 {object} OperationResponse{data=NodeWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node update","scope":"nodes:write","effect":"write","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id} [patch]
func updateNode(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body NodeWriteBody
	if err := decodeBodyFields("openflare_node_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	req, err := mapNodeWriteInput(actor, body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	updated, err := node.UpdateNode(ctx, id, req)
	if err != nil {
		return nil, resourceFailure(ctx, "update node", err)
	}
	return NodeWriteResult{Node: nodeSummaryWithDesired(ctx, updated), State: savedState}, nil
}

// @ID openflare_node_delete
// @Summary Delete a node record
// @Description Remove a registered node record and its control-plane associations.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Success 200 {object} OperationResponse{data=NodeDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node delete","scope":"nodes:write","effect":"write","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id} [delete]
func deleteNode(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := node.DeleteNode(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete node", err)
	}
	return NodeDeleted{NodeRecordID: decimalID(id), State: savedState}, nil
}

// @ID openflare_node_quarantine
// @Summary Quarantine a node and revoke its active session
// @Description Mark the node quarantined, revoke its token, disconnect WebSocket control channels, and optionally rotate delivered ACME certificates.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Param body body NodeQuarantineBody true "Quarantine options"
// @Success 200 {object} OperationResponse{data=NodeQuarantineOutput}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node quarantine","scope":"nodes:write","effect":"write","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id}/quarantine [post]
func quarantineNode(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body NodeQuarantineBody
	if err := decodeBodyFields("openflare_node_quarantine", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	res, err := node.QuarantineNode(ctx, id, node.QuarantineInput{Reason: body.Reason, RotateACMECerts: body.RotateACMECerts})
	if err != nil {
		return nil, resourceFailure(ctx, "quarantine node", err)
	}
	rotated := make([]string, 0, len(res.RotatedCertificateIDs))
	for _, certID := range res.RotatedCertificateIDs {
		rotated = append(rotated, decimalID(certID))
	}
	return NodeQuarantineOutput{
		Node: nodeSummaryWithDesired(ctx, res.Node), RotatedCertificateIDs: rotated,
		DNSSwitchedGroups: res.DNSSwitchedGroups, DNSUnbackedGroups: res.DNSUnbackedGroups, State: savedState,
	}, nil
}

// @ID openflare_node_unquarantine
// @Summary Unquarantine a node record
// @Description Clear quarantine status on a node without exposing the newly issued node credential. Retrieve credentials in the web console.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Success 200 {object} OperationResponse{data=NodeWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node unquarantine","scope":"nodes:write","effect":"write","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id}/unquarantine [post]
func unquarantineNode(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := node.UnquarantineNode(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "unquarantine node", err)
	}
	return NodeWriteResult{Node: nodeSummaryWithDesired(ctx, view), State: savedState}, nil
}

// @ID openflare_node_force_sync
// @Summary Force configuration synchronization on an online edge node
// @Description Push an immediate configuration synchronization command over WebSocket to the selected online Pingora edge node.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Success 200 {object} OperationResponse{data=NodeWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node force-sync","scope":"nodes:write","effect":"write","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id}/force-sync [post]
func forceSyncNode(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := node.RequestForceSync(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "force sync node", err)
	}
	return NodeWriteResult{Node: nodeSummaryWithDesired(ctx, view), State: savedState}, nil
}

// @ID openflare_node_edge_restart
// @Summary Request an edge service restart on a node
// @Description Send an edge restart command to the selected non-quarantined node.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Success 200 {object} OperationResponse{data=NodeWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node edge-restart","scope":"nodes:write","effect":"write","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id}/edge-restart [post]
func restartEdgeNode(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	view, err := node.RequestEdgeRestart(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "restart edge node", err)
	}
	return NodeWriteResult{Node: nodeSummaryWithDesired(ctx, view), State: savedState}, nil
}

// @ID openflare_node_agent_release
// @Summary Check available agent release for a node
// @Description Query the latest release metadata and update availability for a node's channel.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Param channel query string false "Release channel (stable or preview)" Enums(stable,preview)
// @Success 200 {object} OperationResponse{data=node.AgentReleaseInfo}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node agent-release","scope":"nodes:read","effect":"read","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id}/agent-release [get]
func getNodeAgentRelease(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	info, err := node.GetAgentRelease(ctx, id, input["channel"])
	if err != nil {
		return nil, resourceFailure(ctx, "get node agent release", err)
	}
	return info, nil
}

// @ID openflare_node_agent_update
// @Summary Request a managed agent update on a node
// @Description Trigger an agent or edge binary self-update on the selected node.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Param body body NodeAgentUpdateBody true "Agent update target"
// @Success 200 {object} OperationResponse{data=NodeWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node agent-update","scope":"nodes:write","effect":"write","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id}/agent-update [post]
func updateNodeAgent(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body NodeAgentUpdateBody
	if err := decodeBodyFields("openflare_node_agent_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	view, err := node.RequestAgentUpdate(ctx, id, node.AgentUpdateInput{Channel: body.Channel, TagName: body.TagName})
	if err != nil {
		return nil, resourceFailure(ctx, "update node agent", err)
	}
	return NodeWriteResult{Node: nodeSummaryWithDesired(ctx, view), State: savedState}, nil
}

// @ID openflare_node_cert_deliveries
// @Summary List TLS certificate delivery history for a node
// @Description Return metadata about TLS certificates delivered to the selected node without private keys.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Success 200 {object} OperationResponse{data=NodeCertificateDeliveries}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"node cert-deliveries","scope":"nodes:read","effect":"read","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id}/certificate-deliveries [get]
func listNodeCertDeliveries(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	items, err := node.ListNodeCertificateDeliveries(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "list node certificate deliveries", err)
	}
	return NodeCertificateDeliveries{NodeRecordID: decimalID(id), Deliveries: items}, nil
}

// @ID openflare_node_cleanup_health
// @Summary Clean up recorded health events for a node
// @Description Delete stored health alert events associated with the selected node record.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Success 200 {object} OperationResponse{data=NodeHealthCleanupOutput}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"node cleanup-health","scope":"nodes:write","effect":"write","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id}/health/cleanup [post]
func cleanupNodeHealth(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	res, err := node.CleanupHealthEvents(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "cleanup node health events", err)
	}
	return NodeHealthCleanupOutput{NodeRecordID: decimalID(id), DeletedCount: res.DeletedCount, State: savedState}, nil
}

// @ID openflare_node_runtime_logs
// @Summary Capture a bounded snapshot of live node runtime logs
// @Description Subscribe briefly to the live runtime log stream of an online edge node and return collected lines up to duration_seconds or max_lines.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Param duration_seconds query integer false "Capture window in seconds (1 to 10)" minimum(1) maximum(10) default(2)
// @Param max_lines query integer false "Maximum number of log lines to return (1 to 200)" minimum(1) maximum(200) default(50)
// @Success 200 {object} OperationResponse{data=NodeRuntimeLogsSnapshot}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node runtime-logs","scope":"nodes:read","effect":"read","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id}/runtime-logs [get]
func snapshotNodeRuntimeLogs(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	nodeView, err := node.GetNode(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get node", err)
	}
	if nodeView.IsQuarantined {
		return nil, &operationError{409, errCodeConflict, "node is quarantined"}
	}
	stream, err := websocket.OpenRuntimeLogStream(ctx, nodeView.NodeID)
	if err != nil {
		if errors.Is(err, websocket.ErrRuntimeLogsUnavailable) {
			return nil, &operationError{409, errCodeConflict, err.Error()}
		}
		return nil, resourceFailure(ctx, "open node runtime logs", err)
	}
	defer stream.Close()
	readyCtx, cancel := context.WithTimeout(ctx, websocket.RuntimeLogHandshakeTimeout)
	defer cancel()
	if err := websocket.WaitRuntimeLogReady(readyCtx, stream); err != nil {
		if errors.Is(err, websocket.ErrRuntimeLogsUnavailable) {
			return nil, &operationError{409, errCodeConflict, err.Error()}
		}
		return nil, resourceFailure(ctx, "wait node runtime logs", err)
	}
	durationSec := inputInt(input, "duration_seconds")
	if durationSec <= 0 {
		durationSec = defaultRuntimeLogDurationSeconds
	}
	if durationSec > maxRuntimeLogDurationSeconds {
		durationSec = maxRuntimeLogDurationSeconds
	}
	maxLines := inputInt(input, "max_lines")
	if maxLines <= 0 {
		maxLines = defaultRuntimeLogMaxLines
	}
	if maxLines > maxRuntimeLogMaxLines {
		maxLines = maxRuntimeLogMaxLines
	}
	lines, truncated, timedOut := captureNodeLogLines(ctx, stream, time.Duration(durationSec)*time.Second, maxLines)
	return NodeRuntimeLogsSnapshot{
		NodeRecordID: decimalID(id), NodeID: nodeView.NodeID, Lines: lines, Truncated: truncated, TimedOut: timedOut,
	}, nil
}

func captureNodeLogLines(ctx context.Context, stream *websocket.RuntimeLogStream, window time.Duration, maxLines int) ([]string, bool, bool) {
	timer := time.NewTimer(window)
	defer timer.Stop()
	lines := make([]string, 0)
	for len(lines) < maxLines {
		select {
		case <-ctx.Done():
			return lines, false, true
		case <-stream.Done:
			return lines, false, false
		case <-timer.C:
			return lines, false, true
		case frame, ok := <-stream.Frames:
			if !ok {
				return lines, false, false
			}
			for _, line := range frame.Lines {
				lines = append(lines, line)
				if len(lines) >= maxLines {
					return lines, true, false
				}
			}
		}
	}
	return lines, false, false
}

// @ID openflare_node_tag_list
// @Summary List node routing and region tags
// @Description Return routing and region tags owned by the authenticated administrator.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param kind query string false "Filter by tag kind (ordinary or region)" Enums(ordinary,region)
// @Success 200 {object} OperationResponse{data=NodeTagList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"node-tag list","scope":"nodes:read","effect":"read"}
// @Router /api/v1/automation/node-tags [get]
func listNodeTags(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	items, err := node.ListTags(ctx, actor.userID, input["kind"])
	if err != nil {
		return nil, resourceFailure(ctx, "list node tags", err)
	}
	results := make([]NodeTagSummary, 0, len(items))
	for i := range items {
		results = append(results, summarizeNodeTag(&items[i]))
	}
	return NodeTagList{Results: results}, nil
}

func mapNodeTagInput(body NodeTagBody) (node.TagInput, error) {
	out := node.TagInput{
		Kind: body.Kind, Name: body.Name, Slug: body.Slug, Color: body.Color, Description: body.Description,
	}
	if body.DefaultWeight != "" {
		w, err := strconv.ParseFloat(body.DefaultWeight, 64)
		if err != nil {
			return out, err
		}
		out.DefaultWeight = &w
	}
	return out, nil
}

// @ID openflare_node_tag_create
// @Summary Create a node routing or region tag
// @Description Create an ordinary routing tag or a region placement tag.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body NodeTagBody true "Node tag definition"
// @Success 200 {object} OperationResponse{data=NodeTagWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node-tag create","scope":"nodes:write","effect":"write"}
// @Router /api/v1/automation/node-tags [post]
func createNodeTag(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	var body NodeTagBody
	if err := decodeBodyFields("openflare_node_tag_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	req, err := mapNodeTagInput(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	created, err := node.CreateTag(ctx, actor.userID, req)
	if err != nil {
		return nil, resourceFailure(ctx, "create node tag", err)
	}
	return NodeTagWriteResult{Tag: summarizeNodeTag(created), State: savedState}, nil
}

// @ID openflare_node_tag_update
// @Summary Update a node routing or region tag
// @Description Update the display name, slug, color, description, or default weight of an existing tag. Tag kind cannot be changed.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param tag_id path string true "Node tag ID from openflare_node_tag_list"
// @Param body body NodeTagBody true "Updated node tag definition"
// @Success 200 {object} OperationResponse{data=NodeTagWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node-tag update","scope":"nodes:write","effect":"write","parameters":{"tag_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/node-tags/{tag_id} [patch]
func updateNodeTag(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "tag_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body NodeTagBody
	if err := decodeBodyFields("openflare_node_tag_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	req, err := mapNodeTagInput(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	updated, err := node.UpdateTag(ctx, actor.userID, id, req)
	if err != nil {
		return nil, resourceFailure(ctx, "update node tag", err)
	}
	return NodeTagWriteResult{Tag: summarizeNodeTag(updated), State: savedState}, nil
}

// @ID openflare_node_tag_delete
// @Summary Delete an unused node tag
// @Description Delete a node tag. Region tags currently referenced by nodes or active placements cannot be deleted.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param tag_id path string true "Node tag ID from openflare_node_tag_list"
// @Success 200 {object} OperationResponse{data=NodeTagDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node-tag delete","scope":"nodes:write","effect":"write","parameters":{"tag_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/node-tags/{tag_id} [delete]
func deleteNodeTag(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "tag_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := node.DeleteTag(ctx, actor.userID, id); err != nil {
		return nil, resourceFailure(ctx, "delete node tag", err)
	}
	return NodeTagDeleted{TagID: decimalID(id), State: savedState}, nil
}
