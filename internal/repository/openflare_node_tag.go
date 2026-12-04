// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// NodeTagBindingSpec defines a desired tag binding for a node.
type NodeTagBindingSpec struct {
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

// ListOpenFlareNodeTags returns all defined node routing tags ordered by ID.
func ListOpenFlareNodeTags(ctx context.Context, ownerID uint64, kind string) ([]model.OpenFlareNodeTag, error) {
	var tags []model.OpenFlareNodeTag
	query := db.DB(ctx).Where("owner_user_id = ?", ownerID)
	if kind != "" {
		query = query.Where("kind = ?", kind)
	}
	err := query.Order("id ASC").Find(&tags).Error
	return tags, err
}

// GetOpenFlareNodeTagByID returns a node tag by primary key.
func GetOpenFlareNodeTagByID(ctx context.Context, ownerID uint64, id uint) (*model.OpenFlareNodeTag, error) {
	var tag model.OpenFlareNodeTag
	if err := db.DB(ctx).Where("owner_user_id = ?", ownerID).First(&tag, id).Error; err != nil {
		return nil, err
	}
	return &tag, nil
}

// LockNodeRegionForReferenceTx serializes a region assignment with region deletion.
func LockNodeRegionForReferenceTx(tx *gorm.DB, ownerID uint64, id uint) error {
	if id == 0 {
		return nil
	}
	var tag model.OpenFlareNodeTag
	return tx.Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).
		Where("id = ? AND owner_user_id = ? AND kind = ?", id, ownerID, model.NodeTagRegion).Take(&tag).Error
}

// CreateOpenFlareNodeTag creates a new node tag.
func CreateOpenFlareNodeTag(ctx context.Context, tag *model.OpenFlareNodeTag) error {
	return db.DB(ctx).Create(tag).Error
}

// SaveOpenFlareNodeTag persists changes to an existing node tag.
func SaveOpenFlareNodeTag(ctx context.Context, tag *model.OpenFlareNodeTag) error {
	result := db.DB(ctx).Model(tag).Where("owner_user_id = ?", tag.OwnerUserID).
		Select("Name", "Slug", "Color", "Description", "DefaultWeight").Updates(tag)
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

// DeleteOpenFlareNodeTag removes a node tag and all its node bindings atomically.
func DeleteOpenFlareNodeTag(ctx context.Context, ownerID uint64, id uint) error {
	return db.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var deleted model.OpenFlareNodeTag
		res := tx.Clauses(clause.Returning{Columns: []clause.Column{{Name: "kind"}}}).
			Where("id = ? AND owner_user_id = ?", id, ownerID).Delete(&deleted)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if deleted.Kind == model.NodeTagRegion {
			if err := checkNodeRegionReferences(tx, id); err != nil {
				return err
			}
		}
		return tx.Where("tag_id = ?", id).Delete(&model.OpenFlareNodeTagBinding{}).Error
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

// DeleteOpenFlareNodeTagBindings removes all references for a deleted node.
func DeleteOpenFlareNodeTagBindings(ctx context.Context, nodeID string) error {
	err := db.DB(ctx).Where("node_id = ?", nodeID).Delete(&model.OpenFlareNodeTagBinding{}).Error
	if db.IsMissingTableError(err) {
		return nil
	}
	return err
}

// replaceOpenFlareNodeTagBindings runs inside the owning node write transaction.
func replaceOpenFlareNodeTagBindings(tx *gorm.DB, node *model.OpenFlareNode, specs []NodeTagBindingSpec) error {
	var ids []uint
	var slugs []string
	for _, spec := range specs {
		if spec.TagID != 0 {
			ids = append(ids, spec.TagID)
		} else {
			slugs = append(slugs, spec.Slug)
		}
	}
	var tags []model.OpenFlareNodeTag
	if len(specs) > 0 {
		err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
			Where("owner_user_id = ? AND (id IN ? OR slug IN ?)", node.OwnerUserID, ids, slugs).
			Order("id ASC").Find(&tags).Error
		if err != nil {
			return err
		}
	}
	byID := make(map[uint]model.OpenFlareNodeTag, len(tags))
	bySlug := make(map[string]model.OpenFlareNodeTag, len(tags))
	for _, tag := range tags {
		byID[tag.ID] = tag
		bySlug[tag.Slug] = tag
	}
	seen := make(map[uint]bool, len(specs))
	rows := make([]model.OpenFlareNodeTagBinding, 0, len(specs))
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
		if tag.Kind == model.NodeTagRegion {
			regions++
			override = nil
		}
		rows = append(rows, model.OpenFlareNodeTagBinding{NodeID: node.NodeID, TagID: tag.ID, WeightOverride: override})
	}
	if node.NodeType == model.OpenFlareComputeNodeType && regions > 1 {
		return ErrMultipleNodeRegions
	}
	if err := tx.Where("node_id = ?", node.NodeID).Delete(&model.OpenFlareNodeTagBinding{}).Error; err != nil {
		return err
	}
	if len(rows) > 0 {
		return tx.Create(&rows).Error
	}
	return nil
}

// ListNodeTagSummariesByNodeIDs returns resolved tag summaries grouped by node ID.
func ListNodeTagSummariesByNodeIDs(ctx context.Context, nodeIDs []string) (map[string][]model.NodeTagSummary, error) {
	return listNodeTagSummariesByNodeIDs(db.DB(ctx), nodeIDs)
}

func listNodeTagSummariesByNodeIDs(conn *gorm.DB, nodeIDs []string) (map[string][]model.NodeTagSummary, error) {
	result := make(map[string][]model.NodeTagSummary, len(nodeIDs))
	if len(nodeIDs) == 0 {
		return result, nil
	}

	var rows []nodeTagBindingSummaryRow
	err := conn.
		Table("of_node_tag_bindings AS b").
		Select("b.node_id, b.tag_id, t.owner_user_id, t.kind, t.slug, t.name, t.color, t.default_weight, b.weight_override").
		Joins("JOIN of_node_tags AS t ON t.id = b.tag_id").
		Where("b.node_id IN ?", nodeIDs).
		Order("b.id ASC").
		Scan(&rows).Error
	if err != nil {
		if db.IsMissingTableError(err) {
			return result, nil
		}
		return nil, err
	}

	for _, row := range rows {
		effective := row.DefaultWeight
		if row.WeightOverride != nil && *row.WeightOverride > 0 {
			effective = *row.WeightOverride
		}
		if effective <= 0 {
			effective = 1.0
		}
		var override *float64
		if row.WeightOverride != nil {
			v := *row.WeightOverride
			override = &v
		}
		result[row.NodeID] = append(result[row.NodeID], model.NodeTagSummary{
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
