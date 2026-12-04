// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrAttackGroupReferenced indicates deletion would leave a dangling WAF reference.
var ErrAttackGroupReferenced = errors.New("attack protection group is referenced by a WAF flow")

// DeleteAttackGroup checks all flows while holding the target attack-group lock.
func DeleteAttackGroup(ctx context.Context, id uint, referenced func(string) (bool, error)) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if tx == nil {
			return db.ErrDatabaseNotInitialized
		}
		var group model.OpenFlareAttackGroup
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id").Take(&group, id).Error; err != nil {
			return err
		}
		var flows []model.OpenFlareWAFRuleGroup
		if err := tx.Select("graph").Find(&flows).Error; err != nil {
			return err
		}
		for _, flow := range flows {
			inUse, err := referenced(flow.Graph)
			if err != nil {
				return err
			}
			if inUse {
				return ErrAttackGroupReferenced
			}
		}
		return tx.Delete(&group).Error
	})
}

// ListAttackGroups returns all groups or only those matching ids.
func ListAttackGroups(ctx context.Context, ids []uint) ([]model.OpenFlareAttackGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	groups := make([]model.OpenFlareAttackGroup, 0)
	if len(ids) != 0 {
		conn = conn.Where("id IN ?", ids)
	}
	err := conn.Order("id ASC").Find(&groups).Error
	return groups, err
}

// SaveAttackGroup creates a group or updates one at group.ID.
func SaveAttackGroup(ctx context.Context, group *model.OpenFlareAttackGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	if group.ID == 0 {
		if group.RuleOverrides == nil {
			group.RuleOverrides = map[string]string{}
		}
		return conn.Create(group).Error
	}
	fields := []string{"Name", "Levels", "UpdatedAt"}
	if group.RuleOverrides != nil {
		fields = append(fields, "RuleOverrides")
	}
	result := conn.Model(group).Clauses(clause.Returning{}).Select(fields).Updates(group)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
