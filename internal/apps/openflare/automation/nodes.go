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

// NodeWriteBody defines update fields for a node without exposing credentials.
type NodeWriteBody struct {
	// Node display name.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Node type: edge_node or compute_node (defaults to edge_node).
	NodeType string `json:"node_type,omitempty" enums:"edge_node,compute_node"`
	// Optional IPv4 or IPv6 address.
	IP string `json:"ip,omitempty" maxLength:"64"`
	// Lock the configured IP against automatic heartbeat overwrites.
	IPManualOverride *bool `json:"ip_manual_override,omitempty"`
	// Manual IPv4 address. Send an empty string to resume discovery.
	IPv4Override *string `json:"ipv4_override,omitempty" maxLength:"64"`
	// Manual IPv6 address. Send an empty string to resume discovery.
	IPv6Override *string `json:"ipv6_override,omitempty" maxLength:"64"`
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

// NodeControlBody selects a control operation to execute on a node.
type NodeControlBody struct {
	// Lifecycle or sync action: quarantine, force_sync, edge_restart, or agent_update.
	Action string `json:"action" binding:"required" enums:"quarantine,force_sync,edge_restart,agent_update"`
	// Operator reason when action is quarantine.
	Reason string `json:"reason,omitempty" maxLength:"255"`
	// Whether to rotate and revoke ACME certs recently delivered to the quarantined node.
	RotateACMECerts bool `json:"rotate_acme_certs,omitempty"`
	// Release channel when action is agent_update: stable or preview.
	Channel string `json:"channel,omitempty" enums:"stable,preview"`
	// Optional explicit release tag name when action is agent_update.
	TagName string `json:"tag_name,omitempty" maxLength:"64"`
}

// NodeWriteResult confirms a node mutation without returning node credentials.
type NodeWriteResult struct {
	Node  NodeSummary `json:"node"`
	State string      `json:"state"`
}

// NodeControlOutput reports the result of a node control action.
type NodeControlOutput struct {
	Node                  NodeSummary `json:"node"`
	Action                string      `json:"action"`
	RotatedCertificateIDs []string    `json:"rotated_certificate_ids,omitempty"`
	DNSSwitchedGroups     []string    `json:"dns_switched_groups,omitempty"`
	DNSUnbackedGroups     []string    `json:"dns_unbacked_groups,omitempty"`
	State                 string      `json:"state"`
}

// NodeDeleted confirms deletion of a node record.
type NodeDeleted struct {
	NodeRecordID string `json:"node_record_id"`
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

func registerNodeBindings(handlers map[string]operationFunc) {
	handlers["openflare_node_update"] = updateNode
	handlers["openflare_node_delete"] = deleteNode
	handlers["openflare_node_control"] = controlNode
	handlers["openflare_node_runtime_logs"] = snapshotNodeRuntimeLogs
	handlers["openflare_node_tag_list"] = listNodeTags
}

func mapNodeWriteInput(actor identity, body NodeWriteBody) (node.Input, error) {
	out := node.Input{
		OwnerUserID:      actor.userID,
		Name:             body.Name,
		NodeType:         body.NodeType,
		IP:               body.IP,
		IPManualOverride: body.IPManualOverride, IPv4Override: body.IPv4Override, IPv6Override: body.IPv6Override,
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
			parsed, err := parseBodyID(item.TagID, "tag_id")
			if err != nil {
				return out, err
			}
			binding.TagID = parsed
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

// @ID openflare_node_update
// @Summary Update node configuration and routing tags
// @Description Update node name, IP override, geo coordinates, capacity weights, and tag bindings.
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

// @ID openflare_node_control
// @Summary Quarantine, force-sync, restart edge, or update agent on a node
// @Description Execute a control operation on one node: quarantine (revokes token, disconnects channels, optionally rotates ACME certs), force_sync (re-apply config), edge_restart (restart edge service), or agent_update (managed binary update). Unquarantine remains in the web console so rotated node credentials stay out of automation channels.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Param body body NodeControlBody true "Node control action and options"
// @Success 200 {object} OperationResponse{data=NodeControlOutput}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"node control","scope":"nodes:write","effect":"write","parameters":{"node_record_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/nodes/{node_record_id}/control [post]
func controlNode(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "node_record_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body NodeControlBody
	if err := decodeBodyFields("openflare_node_control", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	switch body.Action {
	case "quarantine":
		res, err := node.QuarantineNode(ctx, id, node.QuarantineInput{Reason: body.Reason, RotateACMECerts: body.RotateACMECerts})
		if err != nil {
			return nil, resourceFailure(ctx, "quarantine node", err)
		}
		rotated := make([]string, 0, len(res.RotatedCertificateIDs))
		for _, certID := range res.RotatedCertificateIDs {
			rotated = append(rotated, decimalID(certID))
		}
		return NodeControlOutput{
			Node: nodeSummaryWithDesired(ctx, res.Node), Action: body.Action,
			RotatedCertificateIDs: rotated, DNSSwitchedGroups: res.DNSSwitchedGroups,
			DNSUnbackedGroups: res.DNSUnbackedGroups, State: savedState,
		}, nil
	case "force_sync":
		view, err := node.RequestForceSync(ctx, id)
		if err != nil {
			return nil, resourceFailure(ctx, "force sync node", err)
		}
		return NodeControlOutput{Node: nodeSummaryWithDesired(ctx, view), Action: body.Action, State: savedState}, nil
	case "edge_restart":
		view, err := node.RequestEdgeRestart(ctx, id)
		if err != nil {
			return nil, resourceFailure(ctx, "restart edge node", err)
		}
		return NodeControlOutput{Node: nodeSummaryWithDesired(ctx, view), Action: body.Action, State: savedState}, nil
	case "agent_update":
		view, err := node.RequestAgentUpdate(ctx, id, node.AgentUpdateInput{Channel: body.Channel, TagName: body.TagName})
		if err != nil {
			return nil, resourceFailure(ctx, "update node agent", err)
		}
		return NodeControlOutput{Node: nodeSummaryWithDesired(ctx, view), Action: body.Action, State: savedState}, nil
	default:
		return nil, invalidArguments(errors.New("action must be one of quarantine, force_sync, edge_restart, or agent_update"))
	}
}

// @ID openflare_node_runtime_logs
// @Summary Snapshot live runtime logs from a connected node
// @Description Open the node's runtime log stream over WebSocket and return bounded log lines collected within duration_seconds.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param node_record_id path string true "Decimal control-plane record ID from openflare_node_list"
// @Param duration_seconds query integer false "Capture window in seconds (1 to 10)" minimum(1) maximum(10) default(2)
// @Param max_lines query integer false "Maximum log lines to collect (1 to 200)" minimum(1) maximum(200) default(50)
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
