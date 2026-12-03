// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// ListOpenFlareNodePage returns a bounded page and the count for the same filters.
func ListOpenFlareNodePage(ctx context.Context, query model.OpenFlareNodeListQuery) ([]model.OpenFlareNode, int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, 0, errors.New(errDatabaseNotInitialized)
	}
	filtered := filterOpenFlareNodes(conn.Model(&model.OpenFlareNode{}), query)
	var total int64
	if err := filtered.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	nodes := make([]model.OpenFlareNode, 0)
	err := filtered.Order("id DESC").Limit(query.PageSize).Offset((query.Page - 1) * query.PageSize).Find(&nodes).Error
	return nodes, total, err
}

func filterOpenFlareNodes(query *gorm.DB, filters model.OpenFlareNodeListQuery) *gorm.DB {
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
	if filters.NodeType == "edge_node" {
		query = query.Where("(node_type = ? OR node_type = '')", filters.NodeType)
	} else if filters.NodeType != "" {
		query = query.Where("node_type = ?", filters.NodeType)
	}
	cutoff := filters.Now.Add(-model.OpenFlareNodeHeartbeatTimeout)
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
