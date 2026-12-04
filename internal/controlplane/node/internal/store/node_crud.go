// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// SingleOwner returns the sole active non-system administrator ID when unambiguous.
func SingleOwner(ctx context.Context) (uint64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	const uniqueAdminQueryLimit = 2
	var ids []uint64
	err := conn.Model(&model.User{}).Where("is_active = ? AND is_admin = ? AND username <> ?", true, true, "system").
		Limit(uniqueAdminQueryLimit).Pluck("id", &ids).Error
	if err != nil || len(ids) != 1 {
		return 0, err
	}
	return ids[0], nil
}

// ListNodePage returns a filtered node page and the total matching row count.
func ListNodePage(ctx context.Context, query model.OpenFlareNodeListQuery) ([]model.OpenFlareNode, int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, 0, db.ErrDatabaseNotInitialized
	}
	filtered := filterNodes(conn.Model(&model.OpenFlareNode{}), query)
	var total int64
	if err := filtered.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	nodes := make([]model.OpenFlareNode, 0)
	err := filtered.Order("id DESC").Limit(query.PageSize).Offset((query.Page - 1) * query.PageSize).Find(&nodes).Error
	return nodes, total, err
}

func filterNodes(query *gorm.DB, filters model.OpenFlareNodeListQuery) *gorm.DB {
	if filters.Search != "" {
		escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(filters.Search)
		pattern := "%" + escaped + "%"
		query = query.Where(`(
			LOWER(name) LIKE LOWER(?) ESCAPE '!' OR LOWER(node_id) LIKE LOWER(?) ESCAPE '!'
			OR LOWER(ip) LIKE LOWER(?) ESCAPE '!' OR LOWER(geo_name) LIKE LOWER(?) ESCAPE '!'
			OR EXISTS (
				SELECT 1 FROM of_node_system_profiles
				WHERE of_node_system_profiles.node_id = of_nodes.node_id AND LOWER(os_name) LIKE LOWER(?) ESCAPE '!'
			)
		)`, pattern, pattern, pattern, pattern, pattern)
	}
	if filters.NodeType == model.OpenFlareEdgeNodeType {
		query = query.Where("(node_type = ? OR node_type = '')", filters.NodeType)
	} else if filters.NodeType != "" {
		query = query.Where("node_type = ?", filters.NodeType)
	}
	cutoff := filters.Now.UTC().Add(-model.OpenFlareNodeHeartbeatTimeout)
	switch filters.Status {
	case "quarantined":
		query = query.Where("quarantined_at IS NOT NULL AND quarantined_at <> ?", time.Time{})
	case "pending":
		query = query.Where("(quarantined_at IS NULL OR quarantined_at = ?)", time.Time{}).
			Where("(last_seen_at IS NULL OR last_seen_at = ?)", time.Time{})
	case "online":
		query = query.Where("(quarantined_at IS NULL OR quarantined_at = ?)", time.Time{}).
			Where("last_seen_at >= ? AND last_seen_at <> ?", cutoff, time.Time{})
	case "offline":
		query = query.Where("(quarantined_at IS NULL OR quarantined_at = ?)", time.Time{}).
			Where("last_seen_at < ? AND last_seen_at <> ?", cutoff, time.Time{})
	}
	return query
}

// CreateNode inserts a new node record.
func CreateNode(ctx context.Context, node *model.OpenFlareNode) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create(node).Error
}

// SaveNode persists all columns of node.
func SaveNode(ctx context.Context, node *model.OpenFlareNode) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Save(node).Error
}

// UpdateNodeFields updates the selected fields (or full record when fields is empty).
func UpdateNodeFields(ctx context.Context, node *model.OpenFlareNode, fields ...string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	if len(fields) == 0 {
		return conn.Save(node).Error
	}
	return conn.Model(node).Select(fields).Updates(node).Error
}

// UpdateNodeFieldsStrict updates selected fields and returns gorm.ErrRecordNotFound if no row matched.
func UpdateNodeFieldsStrict(ctx context.Context, node *model.OpenFlareNode, fields ...string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	result := conn.Model(node).Select(fields).Updates(node)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// AcknowledgeEdgeUpdate clears only the requested agent update that the running Edge confirmed.
func AcknowledgeEdgeUpdate(ctx context.Context, node *model.OpenFlareNode) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(node).
		Where("engine = ? AND access_token = ? AND update_requested = ? AND update_tag = ?", node.Engine, node.AccessToken, true, node.UpdateTag).
		Updates(map[string]any{"update_requested": false, "update_tag": "", "update_channel": "stable"}).Error
}

// UpdateNodeColumns applies explicit column updates to node. Empty maps are no-ops.
func UpdateNodeColumns(ctx context.Context, node *model.OpenFlareNode, changes map[string]any) error {
	if node == nil || len(changes) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(node).Updates(changes).Error
}

// DeleteNode deletes a node row by primary key.
func DeleteNode(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Delete(&model.OpenFlareNode{}, id).Error
}
