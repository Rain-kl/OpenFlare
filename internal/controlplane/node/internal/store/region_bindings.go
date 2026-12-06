// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

// ListOwnerRegionBindings returns all owner region memberships for the requested nodes.
func ListOwnerRegionBindings(ctx context.Context, ownerID uint64, nodeIDs []string) (map[string][]uint, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	var rows []struct {
		NodeID string
		TagID  uint
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	err := tagBindingsForNodes(conn, nodeIDs).Select("b.node_id, b.tag_id").
		Where("t.owner_user_id = ? AND t.kind = ?", ownerID, NodeTagRegion).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[string][]uint, len(nodeIDs))
	for _, row := range rows {
		out[row.NodeID] = append(out[row.NodeID], row.TagID)
	}
	return out, nil
}

func tagBindingsForNodes(conn *gorm.DB, nodeIDs []string) *gorm.DB {
	return conn.Table("of_node_tag_bindings AS b").
		Joins("JOIN of_node_tags AS t ON t.id = b.tag_id").
		Where("b.node_id IN ?", nodeIDs)
}
