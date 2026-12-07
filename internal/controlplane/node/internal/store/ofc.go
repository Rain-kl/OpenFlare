// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

const (
	meshNodeColumns      = "node_id, ip, ofc_peer_port, ofc_peer_certificate, owner_user_id, ofc_peer_links_json, ofc_peer_links_at, capabilities_json"
	defaultMeshNodeLimit = 512
)

// ListMeshNodes reads bounded live mesh nodes for an owner scope ordered by node_id.
func ListMeshNodes(ctx context.Context, scope OFCScope, since time.Time, limit int) ([]OpenFlareNode, error) {
	if scope.OwnerUserID == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	if limit <= 0 {
		limit = defaultMeshNodeLimit
	}
	var rows []openFlareNodeRow
	err := liveOFCMembers(conn, scope, since).
		Select(meshNodeColumns).
		Order("node_id ASC").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return openFlareNodesFromRows(rows), nil
}

func liveOFCMembers(conn *gorm.DB, scope OFCScope, since time.Time) *gorm.DB {
	if scope.OwnerUserID == 0 {
		return conn.Model(&openFlareNodeRow{}).Where("1 = 0")
	}
	return conn.Model(&openFlareNodeRow{}).
		Where("owner_user_id = ? AND ofc_peer_port > 0 AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL", scope.OwnerUserID).
		Where("last_seen_at >= ?", since.UTC())
}
