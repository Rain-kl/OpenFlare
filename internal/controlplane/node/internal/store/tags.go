// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TagBindingSpec defines a desired tag binding for a node.
type TagBindingSpec struct {
	TagID          uint
	Slug           string
	WeightOverride *float64
}

var (
	// ErrUnknownNodeTag indicates a tag outside the node's own catalog.
	ErrUnknownNodeTag = errors.New("unknown node tag")
	// ErrMultipleNodeRegions indicates overlapping execution regions on a Compute node.
	ErrMultipleNodeRegions = errors.New("a compute instance can belong to one execution region")
	// ErrNodeRegionInUse indicates that removing a region would invalidate a configured resource.
	ErrNodeRegionInUse = errors.New("node region is in use")
)

type nodeTagBindingSummaryRow struct {
	NodeID         string   `gorm:"column:node_id"`
	TagID          uint     `gorm:"column:tag_id"`
	OwnerUserID    uint64   `gorm:"column:owner_user_id"`
	Kind           string   `gorm:"column:kind"`
	Slug           string   `gorm:"column:slug"`
	Name           string   `gorm:"column:name"`
	Color          string   `gorm:"column:color"`
	DefaultWeight  float64  `gorm:"column:default_weight"`
	WeightOverride *float64 `gorm:"column:weight_override"`
}

// ListTags returns all routing tags owned by ownerID, optionally filtered by kind.
func ListTags(ctx context.Context, ownerID uint64, kind string) ([]OpenFlareNodeTag, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []openFlareNodeTagRow
	query := conn.Where("owner_user_id = ?", ownerID)
	if kind != "" {
		query = query.Where("kind = ?", kind)
	}
	if err := query.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return openFlareNodeTagsFromRows(rows), nil
}

// GetTagByID returns an owner-scoped node tag by primary key.
func GetTagByID(ctx context.Context, ownerID uint64, id uint) (*OpenFlareNodeTag, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var row openFlareNodeTagRow
	if err := conn.Where("owner_user_id = ?", ownerID).First(&row, id).Error; err != nil {
		return nil, err
	}
	return (*OpenFlareNodeTag)(&row), nil
}

// CreateTag creates a new node tag.
func CreateTag(ctx context.Context, tag *OpenFlareNodeTag) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create((*openFlareNodeTagRow)(tag)).Error
}

// SaveTag updates editable metadata columns of an owner-scoped node tag.
func SaveTag(ctx context.Context, tag *OpenFlareNodeTag) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	row := (*openFlareNodeTagRow)(tag)
	result := conn.Model(row).Where("owner_user_id = ?", tag.OwnerUserID).
		Select("Name", "Slug", "Color", "Description", "DefaultWeight").Updates(row)
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

// DeleteTag removes an owner-scoped node tag and its bindings unless a referenced region blocks removal.
func DeleteTag(ctx context.Context, ownerID uint64, id uint) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		var deleted openFlareNodeTagRow
		res := tx.Clauses(clause.Returning{Columns: []clause.Column{{Name: "kind"}}}).
			Where("id = ? AND owner_user_id = ?", id, ownerID).Delete(&deleted)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if deleted.Kind == NodeTagRegion {
			if err := checkNodeRegionReferences(tx, id); err != nil {
				return err
			}
		}
		return tx.Where("tag_id = ?", id).Delete(&openFlareNodeTagBindingRow{}).Error
	})
}

func checkNodeRegionReferences(tx *gorm.DB, id uint) error {
	var used bool
	err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM of_compute_targets WHERE region_id = ?
		UNION ALL SELECT 1 FROM of_proxy_routes WHERE compute_region_id = ?
		UNION ALL SELECT 1 FROM of_tunnels WHERE region_id = ?)`, id, id, id).Scan(&used).Error
	if err == nil && used {
		return ErrNodeRegionInUse
	}
	return err
}

// DeleteTagBindings removes all tag bindings for a deleted node.
func DeleteTagBindings(ctx context.Context, nodeID string) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	err := conn.Where("node_id = ?", nodeID).Delete(&openFlareNodeTagBindingRow{}).Error
	if db.IsMissingTableError(err) {
		return nil
	}
	return err
}

// ReplaceTagBindings atomically validates and replaces node's tag bindings in the active transaction.
func ReplaceTagBindings(ctx context.Context, node *OpenFlareNode, specs []TagBindingSpec) error {
	tx := db.DB(ctx)
	if tx == nil {
		return db.ErrDatabaseNotInitialized
	}
	var ids []uint
	var slugs []string
	for _, spec := range specs {
		if spec.TagID != 0 {
			ids = append(ids, spec.TagID)
		} else {
			slugs = append(slugs, spec.Slug)
		}
	}
	var tags []openFlareNodeTagRow
	if len(specs) > 0 {
		err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).
			Where("owner_user_id = ? AND (id IN ? OR slug IN ?)", node.OwnerUserID, ids, slugs).
			Order("id ASC").Find(&tags).Error
		if err != nil {
			return err
		}
	}
	byID := make(map[uint]openFlareNodeTagRow, len(tags))
	bySlug := make(map[string]openFlareNodeTagRow, len(tags))
	for _, tag := range tags {
		byID[tag.ID] = tag
		bySlug[tag.Slug] = tag
	}
	seen := make(map[uint]bool, len(specs))
	rows := make([]openFlareNodeTagBindingRow, 0, len(specs))
	regions := 0
	for _, spec := range specs {
		tag := byID[spec.TagID]
		if spec.TagID == 0 {
			tag = bySlug[spec.Slug]
		}
		if tag.ID == 0 {
			return ErrUnknownNodeTag
		}
		if seen[tag.ID] {
			continue
		}
		seen[tag.ID] = true
		override := spec.WeightOverride
		if tag.Kind == NodeTagRegion {
			regions++
			override = nil
		}
		rows = append(rows, openFlareNodeTagBindingRow{NodeID: node.NodeID, TagID: tag.ID, WeightOverride: override})
	}
	if node.NodeType == OpenFlareComputeNodeType && regions > 1 {
		return ErrMultipleNodeRegions
	}
	if err := tx.Where("node_id = ?", node.NodeID).Delete(&openFlareNodeTagBindingRow{}).Error; err != nil {
		return err
	}
	if len(rows) > 0 {
		return tx.Create(&rows).Error
	}
	return nil
}

// ListTagSummariesByNodeIDs returns resolved tag summaries grouped by node_id.
func ListTagSummariesByNodeIDs(ctx context.Context, nodeIDs []string) (map[string][]TagSummary, error) {
	result := make(map[string][]TagSummary, len(nodeIDs))
	if len(nodeIDs) == 0 {
		return result, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}

	var rows []nodeTagBindingSummaryRow
	err := tagBindingsForNodes(conn, nodeIDs).
		Select("b.node_id, b.tag_id, t.owner_user_id, t.kind, t.slug, t.name, t.color, t.default_weight, b.weight_override").
		Order("b.id ASC").
		Scan(&rows).Error
	if err != nil {
		if db.IsMissingTableError(err) {
			return result, nil
		}
		return nil, err
	}

	const fallbackEffectiveWeight = 1.0
	for _, row := range rows {
		effective := row.DefaultWeight
		if row.WeightOverride != nil && *row.WeightOverride > 0 {
			effective = *row.WeightOverride
		}
		if effective <= 0 {
			effective = fallbackEffectiveWeight
		}
		var override *float64
		if row.WeightOverride != nil {
			v := *row.WeightOverride
			override = &v
		}
		result[row.NodeID] = append(result[row.NodeID], TagSummary{
			TagID:           row.TagID,
			OwnerUserID:     row.OwnerUserID,
			Kind:            row.Kind,
			Slug:            row.Slug,
			Name:            row.Name,
			Color:           row.Color,
			DefaultWeight:   row.DefaultWeight,
			WeightOverride:  override,
			EffectiveWeight: effective,
		})
	}
	return result, nil
}
