// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package model

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
)

// OFCScope selects one owner's graph. Unassigned nodes retain their legacy group
// until ownership is established.
type OFCScope struct {
	OwnerUserID uint64
	LegacyGroup string
}

// OFCScope returns the node's graph membership scope.
func (node OpenFlareNode) OFCScope() OFCScope {
	if node.OwnerUserID != 0 {
		return OFCScope{OwnerUserID: node.OwnerUserID}
	}
	return OFCScope{LegacyGroup: node.NetworkGroup}
}

// Key keeps owner and legacy records in disjoint namespaces.
func (s OFCScope) Key() string {
	if s.OwnerUserID != 0 {
		return "owner:" + strconv.FormatUint(s.OwnerUserID, 10)
	}
	return "legacy:" + s.LegacyGroup
}

// OpenFlareComputeNodeType identifies a standalone application executor.
const OpenFlareComputeNodeType = "compute_node"

// EdgeUpdateCapability identifies nodes that support managed binary updates.
const EdgeUpdateCapability = "edge_self_update_v1"

// DefaultOFCPeerPort is the UDP listening port assigned to new Edge nodes.
const DefaultOFCPeerPort = 19943

// OpenFlareNode stores an edge, relay, or tunnel client node.
type OpenFlareNode struct {
	PerformancePolicyID        *uint      `json:"-" gorm:"->;index:idx_of_nodes_performance_policy_id"`
	ID                         uint       `json:"id" gorm:"primaryKey;autoIncrement"`
	OwnerUserID                uint64     `json:"owner_user_id,string" gorm:"not null;default:0;index:idx_of_nodes_owner_user_id"`
	NodeID                     string     `json:"node_id" gorm:"uniqueIndex;size:64;not null"`
	Name                       string     `json:"name" gorm:"size:128;not null"`
	IP                         string     `json:"ip" gorm:"size:64;not null;default:''"`
	IPManualOverride           bool       `json:"ip_manual_override" gorm:"not null;default:false"`
	GeoName                    string     `json:"geo_name" gorm:"size:128;not null;default:''"`
	GeoLatitude                *float64   `json:"geo_latitude"`
	GeoLongitude               *float64   `json:"geo_longitude"`
	GeoManualOverride          bool       `json:"geo_manual_override" gorm:"not null;default:false"`
	GeoSource                  string     `json:"geo_source" gorm:"column:geo_source;size:16;not null;default:''"`
	NetworkGroup               string     `json:"network_group" gorm:"column:network_group;size:64;not null;default:''"`
	CapacityBandwidthMbps      int        `json:"capacity_bandwidth_mbps" gorm:"column:capacity_bandwidth_mbps;not null;default:0"`
	CapacityConnections        int        `json:"capacity_connections" gorm:"column:capacity_connections;not null;default:0"`
	CapacityWeight             int        `json:"capacity_weight" gorm:"column:capacity_weight;not null;default:100"`
	ASN                        uint32     `json:"asn" gorm:"column:asn;not null;default:0;index:idx_of_nodes_asn"`
	ASNOrg                     string     `json:"asn_org" gorm:"column:asn_org;size:255;not null;default:''"`
	AccessToken                string     `json:"-" gorm:"column:access_token;size:128;index"`
	AutoUpdateEnabled          bool       `json:"auto_update_enabled" gorm:"not null;default:false"`
	UpdateRequested            bool       `json:"update_requested" gorm:"not null;default:false"`
	UpdateChannel              string     `json:"update_channel" gorm:"size:16;not null;default:'stable'"`
	UpdateTag                  string     `json:"update_tag" gorm:"size:64;not null;default:''"`
	RestartOpenrestyRequested  bool       `json:"restart_openresty_requested" gorm:"not null;default:false"`
	Version                    string     `json:"version" gorm:"size:64;not null;default:''"`
	ExtVersion                 string     `json:"ext_version" gorm:"size:64;not null;default:''"`
	OpenrestyStatus            string     `json:"openresty_status" gorm:"size:16;not null;default:'unknown'"`
	OpenrestyMessage           string     `json:"openresty_message" gorm:"type:text"`
	OpenrestyConnections       int64      `json:"openresty_connections" gorm:"column:openresty_connections;not null;default:0"`
	Engine                     string     `json:"engine" gorm:"size:32;not null;default:'pingora';index"`
	ContractVersion            int        `json:"contract_version" gorm:"not null;default:0"`
	Status                     string     `json:"status" gorm:"size:16;not null;default:'offline'"`
	CurrentVersion             string     `json:"current_version" gorm:"size:32;not null;default:''"`
	LastSeenAt                 *time.Time `json:"last_seen_at"`
	LastError                  string     `json:"last_error" gorm:"type:text"`
	CreatedAt                  time.Time  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt                  time.Time  `json:"updated_at" gorm:"autoUpdateTime"`
	NodeType                   string     `json:"node_type" gorm:"size:32;not null;default:'edge_node'"`
	CapabilitiesJSON           string     `json:"capabilities_json" gorm:"type:text;not null;default:'[]'"`
	QuarantinedAt              *time.Time `json:"quarantined_at" gorm:"index:idx_of_nodes_quarantined_at"`
	QuarantineReason           string     `json:"quarantine_reason" gorm:"size:255;not null;default:''"`
	OFCPeerListenPort          uint16     `json:"ofc_peer_listen_port,omitempty" gorm:"column:ofc_peer_listen_port;not null;default:19943"`
	TunnelIngressPort          uint16     `json:"tunnel_ingress_port" gorm:"not null;default:0"`
	TunnelIngressLivePort      uint16     `json:"tunnel_ingress_live_port" gorm:"not null;default:0"`
	OFCPeerPort                uint16     `json:"-" gorm:"column:ofc_peer_port;not null;default:0"`
	OFCPeerCertificate         string     `json:"-" gorm:"column:ofc_peer_certificate;size:1024;not null;default:''"`
	OFCPeerLinksJSON           string     `json:"-" gorm:"column:ofc_peer_links_json;type:text;not null;default:''"`
	OFCPeerLinksAt             *time.Time `json:"-" gorm:"column:ofc_peer_links_at"`
	ComputeCapacityJSON        string     `json:"-" gorm:"type:text;not null;default:''"`
	ComputeCapacityAt          *time.Time `json:"-"`
	ComputeDirectURL           string     `json:"compute_direct_url,omitempty" gorm:"size:512;not null;default:''"`
	HostFingerprint            string     `json:"host_fingerprint,omitempty" gorm:"size:64;not null;default:''"`
	ComputeInvokeSocket        string     `json:"compute_invoke_socket,omitempty" gorm:"size:512;not null;default:''"`
	ComputeDirectListen        string     `json:"compute_direct_listen,omitempty" gorm:"size:128;not null;default:''"`
	ComputeAdvertisedDirectURL string     `json:"compute_advertised_direct_url,omitempty" gorm:"size:512;not null;default:''"`

	ComputeConnectionMode ComputeConnectionMode `json:"compute_connection_mode,omitempty" gorm:"size:16;not null;default:''"`
	ComputeRelayPoolID    uint                  `json:"compute_relay_pool_id,omitempty" gorm:"not null;default:0"`
}

// TableName returns the GORM table name.
func (OpenFlareNode) TableName() string {
	return "of_nodes"
}

// IsQuarantined reports whether the node has been emergency-quarantined.
func (node *OpenFlareNode) IsQuarantined() bool {
	return node != nil && node.QuarantinedAt != nil && !node.QuarantinedAt.IsZero()
}

// HasCapability reports whether the node advertised a runtime capability.
func (node *OpenFlareNode) HasCapability(name string) bool {
	var capabilities []string
	return json.Unmarshal([]byte(node.CapabilitiesJSON), &capabilities) == nil && slices.Contains(capabilities, name)
}

// EffectiveComputeDirectURL returns primary when non-blank, falling back to advertised.
func EffectiveComputeDirectURL(primary, advertised string) string {
	if trimmed := strings.TrimSpace(primary); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(advertised)
}

// EffectiveComputeDirectURL returns the admin-configured direct HTTP(S) endpoint, falling back to the node's self-advertised URL.
func (node *OpenFlareNode) EffectiveComputeDirectURL() string {
	if node == nil {
		return ""
	}
	return EffectiveComputeDirectURL(node.ComputeDirectURL, node.ComputeAdvertisedDirectURL)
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
