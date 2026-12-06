// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"
)

const (
	// OpenFlareEdgeNodeType identifies an Edge.
	OpenFlareEdgeNodeType = "edge_node"
	// OpenFlareComputeNodeType identifies a standalone application executor.
	OpenFlareComputeNodeType = "compute_node"
	// OpenFlareNodeHeartbeatTimeout is the maximum heartbeat age of an online node.
	OpenFlareNodeHeartbeatTimeout = time.Minute

	// EdgeUpdateCapability identifies nodes that support managed binary updates.
	EdgeUpdateCapability = "edge_self_update_v1"

	// DefaultOFCPeerPort is the UDP listening port assigned to new Edge nodes.
	DefaultOFCPeerPort = 19943

	// DefaultTunnelIngressPort is the TCP listener for inbound OpenFlare Tunnel connections.
	DefaultTunnelIngressPort uint16 = 19944

	// NodeTagOrdinary distinguishes ordinary routing tags from selectable subregions.
	NodeTagOrdinary = "ordinary"
	// NodeTagRegion identifies node tags that represent compute/tunnel execution regions.
	NodeTagRegion = "region"
)

// OFCScope selects one owner's graph. Unassigned nodes (OwnerUserID == 0) never
// share a graph or cache namespace.
type OFCScope struct {
	OwnerUserID uint64
}

// OFCScope returns the node's graph membership scope.
func (node OpenFlareNode) OFCScope() OFCScope {
	return OFCScope{OwnerUserID: node.OwnerUserID}
}

// Key identifies the owner-scoped graph namespace, or "" when unassigned.
func (s OFCScope) Key() string {
	if s.OwnerUserID != 0 {
		return "owner:" + strconv.FormatUint(s.OwnerUserID, 10)
	}
	return ""
}

// OpenFlareNode stores an edge, relay, or tunnel client node.
//
//nolint:dupl // tagless DTO intentionally mirrors openFlareNodeRow for direct conversion
type OpenFlareNode struct {
	PerformancePolicyID       *uint      `json:"-"`
	ID                        uint       `json:"id"`
	OwnerUserID               uint64     `json:"owner_user_id,string"`
	NodeID                    string     `json:"node_id"`
	Name                      string     `json:"name"`
	IP                        string     `json:"ip"`
	IPManualOverride          bool       `json:"ip_manual_override"`
	GeoName                   string     `json:"geo_name"`
	GeoLatitude               *float64   `json:"geo_latitude"`
	GeoLongitude              *float64   `json:"geo_longitude"`
	GeoManualOverride         bool       `json:"geo_manual_override"`
	GeoSource                 string     `json:"geo_source"`
	CapacityBandwidthMbps     int        `json:"capacity_bandwidth_mbps"`
	CapacityConnections       int        `json:"capacity_connections"`
	CapacityWeight            int        `json:"capacity_weight"`
	ASN                       uint32     `json:"asn"`
	ASNOrg                    string     `json:"asn_org"`
	AccessToken               string     `json:"-"`
	AutoUpdateEnabled         bool       `json:"auto_update_enabled"`
	UpdateRequested           bool       `json:"update_requested"`
	UpdateChannel             string     `json:"update_channel"`
	UpdateTag                 string     `json:"update_tag"`
	RestartOpenrestyRequested bool       `json:"restart_openresty_requested"`
	Version                   string     `json:"version"`
	ExtVersion                string     `json:"ext_version"`
	OpenrestyStatus           string     `json:"openresty_status"`
	OpenrestyMessage          string     `json:"openresty_message"`
	OpenrestyConnections      int64      `json:"openresty_connections"`
	Engine                    string     `json:"engine"`
	ContractVersion           int        `json:"contract_version"`
	Status                    string     `json:"status"`
	CurrentVersion            string     `json:"current_version"`
	LastSeenAt                *time.Time `json:"last_seen_at"`
	LastError                 string     `json:"last_error"`
	CreatedAt                 time.Time  `json:"created_at"`
	UpdatedAt                 time.Time  `json:"updated_at"`
	NodeType                  string     `json:"node_type"`
	CapabilitiesJSON          string     `json:"capabilities_json"`
	QuarantinedAt             *time.Time `json:"quarantined_at"`
	QuarantineReason          string     `json:"quarantine_reason"`
	OFCPeerListenPort         uint16     `json:"ofc_peer_listen_port,omitempty"`
	TunnelIngressPort         uint16     `json:"tunnel_ingress_port"`
	TunnelIngressLivePort     uint16     `json:"tunnel_ingress_live_port"`
	OFCPeerPort               uint16     `json:"-"`
	OFCPeerCertificate        string     `json:"-"`
	OFCPeerLinksJSON          string     `json:"-"`
	OFCPeerLinksAt            *time.Time `json:"-"`
	ComputeCapacityJSON       string     `json:"-"`
	ComputeCapacityAt         *time.Time `json:"-"`
	HostFingerprint           string     `json:"host_fingerprint,omitempty"`
	ComputeInvokeSocket       string     `json:"compute_invoke_socket,omitempty"`
} // @name model.OpenFlareNode

// IsQuarantined reports whether the node has been emergency-quarantined.
func (node *OpenFlareNode) IsQuarantined() bool {
	return node != nil && node.QuarantinedAt != nil && !node.QuarantinedAt.IsZero()
}

// HasCapability reports whether the node advertised a runtime capability.
func (node *OpenFlareNode) HasCapability(name string) bool {
	var capabilities []string
	return json.Unmarshal([]byte(node.CapabilitiesJSON), &capabilities) == nil && slices.Contains(capabilities, name)
}

//nolint:dupl // GORM persistence row mirrors OpenFlareNode layout
type openFlareNodeRow struct {
	PerformancePolicyID       *uint      `json:"-" gorm:"->;index:idx_of_nodes_performance_policy_id"`
	ID                        uint       `json:"id" gorm:"primaryKey;autoIncrement"`
	OwnerUserID               uint64     `json:"owner_user_id,string" gorm:"not null;default:0;index:idx_of_nodes_owner_user_id"`
	NodeID                    string     `json:"node_id" gorm:"uniqueIndex;size:64;not null"`
	Name                      string     `json:"name" gorm:"size:128;not null"`
	IP                        string     `json:"ip" gorm:"size:64;not null;default:''"`
	IPManualOverride          bool       `json:"ip_manual_override" gorm:"not null;default:false"`
	GeoName                   string     `json:"geo_name" gorm:"size:128;not null;default:''"`
	GeoLatitude               *float64   `json:"geo_latitude"`
	GeoLongitude              *float64   `json:"geo_longitude"`
	GeoManualOverride         bool       `json:"geo_manual_override" gorm:"not null;default:false"`
	GeoSource                 string     `json:"geo_source" gorm:"column:geo_source;size:16;not null;default:''"`
	CapacityBandwidthMbps     int        `json:"capacity_bandwidth_mbps" gorm:"column:capacity_bandwidth_mbps;not null;default:0"`
	CapacityConnections       int        `json:"capacity_connections" gorm:"column:capacity_connections;not null;default:0"`
	CapacityWeight            int        `json:"capacity_weight" gorm:"column:capacity_weight;not null;default:100"`
	ASN                       uint32     `json:"asn" gorm:"column:asn;not null;default:0;index:idx_of_nodes_asn"`
	ASNOrg                    string     `json:"asn_org" gorm:"column:asn_org;size:255;not null;default:''"`
	AccessToken               string     `json:"-" gorm:"column:access_token;size:128;index"`
	AutoUpdateEnabled         bool       `json:"auto_update_enabled" gorm:"not null;default:false"`
	UpdateRequested           bool       `json:"update_requested" gorm:"not null;default:false"`
	UpdateChannel             string     `json:"update_channel" gorm:"size:16;not null;default:'stable'"`
	UpdateTag                 string     `json:"update_tag" gorm:"size:64;not null;default:''"`
	RestartOpenrestyRequested bool       `json:"restart_openresty_requested" gorm:"not null;default:false"`
	Version                   string     `json:"version" gorm:"size:64;not null;default:''"`
	ExtVersion                string     `json:"ext_version" gorm:"size:64;not null;default:''"`
	OpenrestyStatus           string     `json:"openresty_status" gorm:"size:16;not null;default:'unknown'"`
	OpenrestyMessage          string     `json:"openresty_message" gorm:"type:text"`
	OpenrestyConnections      int64      `json:"openresty_connections" gorm:"column:openresty_connections;not null;default:0"`
	Engine                    string     `json:"engine" gorm:"size:32;not null;default:'pingora';index"`
	ContractVersion           int        `json:"contract_version" gorm:"not null;default:0"`
	Status                    string     `json:"status" gorm:"size:16;not null;default:'offline'"`
	CurrentVersion            string     `json:"current_version" gorm:"size:32;not null;default:''"`
	LastSeenAt                *time.Time `json:"last_seen_at"`
	LastError                 string     `json:"last_error" gorm:"type:text"`
	CreatedAt                 time.Time  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt                 time.Time  `json:"updated_at" gorm:"autoUpdateTime"`
	NodeType                  string     `json:"node_type" gorm:"size:32;not null;default:'edge_node'"`
	CapabilitiesJSON          string     `json:"capabilities_json" gorm:"type:text;not null;default:'[]'"`
	QuarantinedAt             *time.Time `json:"quarantined_at" gorm:"index:idx_of_nodes_quarantined_at"`
	QuarantineReason          string     `json:"quarantine_reason" gorm:"size:255;not null;default:''"`
	OFCPeerListenPort         uint16     `json:"ofc_peer_listen_port,omitempty" gorm:"column:ofc_peer_listen_port;not null;default:19943"`
	TunnelIngressPort         uint16     `json:"tunnel_ingress_port" gorm:"not null;default:0"`
	TunnelIngressLivePort     uint16     `json:"tunnel_ingress_live_port" gorm:"not null;default:0"`
	OFCPeerPort               uint16     `json:"-" gorm:"column:ofc_peer_port;not null;default:0"`
	OFCPeerCertificate        string     `json:"-" gorm:"column:ofc_peer_certificate;size:1024;not null;default:''"`
	OFCPeerLinksJSON          string     `json:"-" gorm:"column:ofc_peer_links_json;type:text;not null;default:''"`
	OFCPeerLinksAt            *time.Time `json:"-" gorm:"column:ofc_peer_links_at"`
	ComputeCapacityJSON       string     `json:"-" gorm:"type:text;not null;default:''"`
	ComputeCapacityAt         *time.Time `json:"-"`
	HostFingerprint           string     `json:"host_fingerprint,omitempty" gorm:"size:64;not null;default:''"`
	ComputeInvokeSocket       string     `json:"compute_invoke_socket,omitempty" gorm:"size:512;not null;default:''"`
}

func (openFlareNodeRow) TableName() string {
	return "of_nodes"
}

func openFlareNodesFromRows(rows []openFlareNodeRow) []OpenFlareNode {
	out := make([]OpenFlareNode, len(rows))
	for i := range rows {
		out[i] = OpenFlareNode(rows[i])
	}
	return out
}

// OpenFlareNodeListQuery describes a bounded node query.
type OpenFlareNodeListQuery struct {
	Page     int
	PageSize int
	Search   string
	Status   string
	NodeType string
	Now      time.Time
}

// OpenFlareNodeTag defines a routing tag or a selectable subregion.
type OpenFlareNodeTag struct {
	ID            uint      `json:"id"`
	OwnerUserID   uint64    `json:"-"`
	Kind          string    `json:"kind"`
	Name          string    `json:"name"`
	Slug          string    `json:"slug"`
	Color         string    `json:"color"`
	Description   string    `json:"description"`
	DefaultWeight float64   `json:"default_weight"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type openFlareNodeTagRow struct {
	ID            uint      `json:"id" gorm:"primaryKey;autoIncrement"`
	OwnerUserID   uint64    `json:"-" gorm:"not null;default:0;uniqueIndex:uidx_of_node_tags_owner_slug"`
	Kind          string    `json:"kind" gorm:"size:16;not null;default:ordinary"`
	Name          string    `json:"name" gorm:"size:64;not null"`
	Slug          string    `json:"slug" gorm:"size:64;not null;uniqueIndex:uidx_of_node_tags_owner_slug"`
	Color         string    `json:"color" gorm:"size:32;not null;default:'blue'"`
	Description   string    `json:"description" gorm:"size:255;not null;default:''"`
	DefaultWeight float64   `json:"default_weight" gorm:"not null;default:1.0"`
	CreatedAt     time.Time `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt     time.Time `json:"updated_at" gorm:"autoUpdateTime"`
}

func (openFlareNodeTagRow) TableName() string {
	return "of_node_tags"
}

func openFlareNodeTagsFromRows(rows []openFlareNodeTagRow) []OpenFlareNodeTag {
	out := make([]OpenFlareNodeTag, len(rows))
	for i := range rows {
		out[i] = OpenFlareNodeTag(rows[i])
	}
	return out
}

// OpenFlareNodeTagBinding assigns a tag to a node with an optional node-specific weight override.
type OpenFlareNodeTagBinding struct {
	ID             uint      `json:"id"`
	NodeID         string    `json:"node_id"`
	TagID          uint      `json:"tag_id"`
	WeightOverride *float64  `json:"weight_override"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type openFlareNodeTagBindingRow struct {
	ID             uint      `json:"id" gorm:"primaryKey;autoIncrement"`
	NodeID         string    `json:"node_id" gorm:"size:64;not null;uniqueIndex:uidx_of_node_tag_bindings_pair"`
	TagID          uint      `json:"tag_id" gorm:"not null;uniqueIndex:uidx_of_node_tag_bindings_pair;index:idx_of_node_tag_bindings_tag"`
	WeightOverride *float64  `json:"weight_override"`
	CreatedAt      time.Time `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt      time.Time `json:"updated_at" gorm:"autoUpdateTime"`
}

func (openFlareNodeTagBindingRow) TableName() string {
	return "of_node_tag_bindings"
}

// TagSummary represents a node's effective tag attachment and resolved weight.
type TagSummary struct {
	TagID           uint     `json:"tag_id"`
	OwnerUserID     uint64   `json:"-"`
	Kind            string   `json:"kind"`
	Slug            string   `json:"slug"`
	Name            string   `json:"name"`
	Color           string   `json:"color"`
	DefaultWeight   float64  `json:"default_weight"`
	WeightOverride  *float64 `json:"weight_override,omitempty"`
	EffectiveWeight float64  `json:"effective_weight"`
} // @name model.NodeTagSummary
