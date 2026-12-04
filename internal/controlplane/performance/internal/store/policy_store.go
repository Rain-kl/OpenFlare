// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package store isolates performance policy persistence inside internal/controlplane/performance.
package store

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	pingoraPolicyNodes = "engine = 'pingora' AND node_type = 'edge_node'"
	assignablePolicy   = "(preset_key IS NULL OR preset_key <> ?)"
)

// ErrInvalidPerformancePolicyNodes indicates that at least one target is not a Pingora edge node.
var ErrInvalidPerformancePolicyNodes = errors.New("all selected nodes must be OpenFlare Edge nodes")

// ErrInheritedPerformancePolicy protects the system policy from deletion and explicit assignment.
var ErrInheritedPerformancePolicy = errors.New("the default performance policy is inherited automatically")

// ListPolicies returns all policies alongside eligible Pingora edge nodes.
func ListPolicies(ctx context.Context) ([]model.OpenFlarePerformancePolicy, []model.PerformancePolicyNode, error) {
	policies := make([]model.OpenFlarePerformancePolicy, 0)
	nodes := make([]model.PerformancePolicyNode, 0)
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if err := tx.Order("id").Find(&policies).Error; err != nil {
			return err
		}
		return tx.Model(&model.OpenFlareNode{}).
			Select("node_id, name, status, performance_policy_id AS policy_id").
			Where(pingoraPolicyNodes).Order("name, node_id").Find(&nodes).Error
	})
	return policies, nodes, err
}

// CreatePolicy persists a new performance policy.
func CreatePolicy(ctx context.Context, policy *model.OpenFlarePerformancePolicy) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create(policy).Error
}

// UpdatePolicy updates an existing performance policy.
func UpdatePolicy(ctx context.Context, policy *model.OpenFlarePerformancePolicy) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return performancePolicyWrite(conn.Model(policy).
		Clauses(clause.Returning{Columns: []clause.Column{{Name: "preset_key"}}}).
		Select("Name", "SettingsJSON", "UpdatedAt").Updates(policy))
}

// EditSettings reads and updates one policy under its row write lock.
func EditSettings(ctx context.Context, id uint, edit func(string) (string, error)) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		var policy model.OpenFlarePerformancePolicy
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).First(&policy, id).Error; err != nil {
			return err
		}
		next, err := edit(policy.SettingsJSON)
		if err != nil {
			return err
		}
		return tx.Model(&policy).Update("settings_json", next).Error
	})
}

// DeletePolicy removes a non-default policy and clears any node assignments.
func DeletePolicy(ctx context.Context, id uint) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		result := tx.Where(assignablePolicy, model.DefaultPerformancePolicyKey).
			Delete(&model.OpenFlarePerformancePolicy{}, id)
		if err := explicitPolicyWrite(tx, id, result); err != nil {
			return err
		}
		return tx.Table((model.OpenFlareNode{}).TableName()).Where("performance_policy_id = ?", id).
			UpdateColumn("performance_policy_id", nil).Error
	})
}

// AssignPolicy replaces the set of Pingora edge nodes assigned to policy id atomically.
func AssignPolicy(ctx context.Context, id uint, nodeIDs []string) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		// Acquire the same write lock used by updates and deletion before touching assignments.
		policy := tx.Model(&model.OpenFlarePerformancePolicy{}).Where("id = ?", id).
			Where(assignablePolicy, model.DefaultPerformancePolicyKey)
		if err := explicitPolicyWrite(tx, id, policy.UpdateColumn("updated_at", gorm.Expr("updated_at"))); err != nil {
			return err
		}
		nodes := tx.Table((model.OpenFlareNode{}).TableName()).Where("performance_policy_id = ?", id)
		if len(nodeIDs) > 0 {
			nodes = nodes.Where("node_id NOT IN ?", nodeIDs)
		}
		if err := nodes.UpdateColumn("performance_policy_id", nil).Error; err != nil {
			return err
		}
		if len(nodeIDs) == 0 {
			return nil
		}
		result := tx.Table((model.OpenFlareNode{}).TableName()).Where(pingoraPolicyNodes).
			Where("node_id IN ?", nodeIDs).UpdateColumn("performance_policy_id", id)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(nodeIDs)) {
			return ErrInvalidPerformancePolicyNodes
		}
		return nil
	})
}

func performancePolicyWrite(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func explicitPolicyWrite(tx *gorm.DB, id uint, result *gorm.DB) error {
	if err := performancePolicyWrite(result); !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var policy model.OpenFlarePerformancePolicy
	if err := tx.Select("preset_key").Take(&policy, id).Error; err != nil {
		return err
	}
	if policy.IsDefault() {
		return ErrInheritedPerformancePolicy
	}
	return gorm.ErrRecordNotFound
}

// GetNodePolicy reads a Pingora edge node's explicit policy JSON or inherited default.
func GetNodePolicy(ctx context.Context, nodeID string) (string, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return "", db.ErrDatabaseNotInitialized
	}
	var policy model.OpenFlarePerformancePolicy
	err := conn.Table("of_nodes AS node").
		Select("COALESCE(assigned.settings_json, inherited.settings_json) AS settings_json").
		Joins("LEFT JOIN of_performance_policies AS assigned ON assigned.id = node.performance_policy_id").
		Joins("LEFT JOIN of_performance_policies AS inherited ON inherited.preset_key = ?", model.DefaultPerformancePolicyKey).
		Where("node.node_id = ? AND node.engine = 'pingora' AND node.node_type = 'edge_node'", nodeID).
		Where("assigned.id IS NOT NULL OR inherited.id IS NOT NULL").
		Take(&policy).Error
	return policy.SettingsJSON, err
}
