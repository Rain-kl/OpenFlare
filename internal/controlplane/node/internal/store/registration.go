// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm/clause"
)

// DefaultTunnelIngressPort is the initial TCP listener for Pingora Edge nodes.
const DefaultTunnelIngressPort = model.DefaultTunnelIngressPort

// InsertDiscoveredEdge persists the initial identity and heartbeat facts.
func InsertDiscoveredEdge(ctx context.Context, ownerID uint64, nodeID, accessToken string, runtime RuntimeState, retryable bool) (uint, bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, false, db.ErrDatabaseNotInitialized
	}
	record := model.OpenFlareNode{
		OwnerUserID: ownerID, NodeID: nodeID, AccessToken: accessToken, NodeType: model.OpenFlareEdgeNodeType,
		Name: runtime.Name, IP: runtime.IP, ASN: runtime.ASN, ASNOrg: runtime.ASNOrg,
		GeoName: runtime.GeoName, GeoSource: runtime.GeoSource, GeoLatitude: runtime.GeoLatitude, GeoLongitude: runtime.GeoLongitude,
		Engine: runtime.Engine, Version: runtime.Version, ExtVersion: runtime.ExtVersion,
		ContractVersion: runtime.ContractVersion, CapabilitiesJSON: runtime.CapabilitiesJSON,
		HostFingerprint: runtime.HostFingerprint, ComputeInvokeSocket: runtime.ComputeInvokeSocket,
		OFCPeerPort: runtime.OFCPeerPort, OFCPeerCertificate: runtime.OFCPeerCertificate,
		OFCPeerLinksJSON: runtime.OFCPeerLinksJSON, OFCPeerLinksAt: runtime.OFCPeerLinksAt,
		TunnelIngressLivePort: runtime.TunnelIngressLivePort,
		Status:                runtime.Status, OpenrestyStatus: runtime.OpenrestyStatus, OpenrestyMessage: runtime.OpenrestyMessage,
		OpenrestyConnections: runtime.OpenrestyConnections, CurrentVersion: runtime.CurrentVersion,
		LastError: runtime.LastError, LastSeenAt: runtime.LastSeenAt,
		UpdateRequested: runtime.UpdateRequested, UpdateChannel: runtime.UpdateChannel, UpdateTag: runtime.UpdateTag,
		RestartOpenrestyRequested: runtime.RestartOpenrestyRequested,
		ComputeCapacityJSON:       runtime.ComputeCapacityJSON, ComputeCapacityAt: runtime.ComputeCapacityAt,
	}
	if retryable {
		conn = conn.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: columnNodeID}}, DoNothing: true})
	}
	result := conn.Create(&record)
	return record.ID, result.RowsAffected != 0, result.Error
}

// SetDefaultTunnelIngress records the port after the caller checked service reservations.
func SetDefaultTunnelIngress(ctx context.Context, id uint) error {
	return db.DB(ctx).Model(&model.OpenFlareNode{}).Where("id = ?", id).
		UpdateColumn("tunnel_ingress_port", DefaultTunnelIngressPort).Error
}
