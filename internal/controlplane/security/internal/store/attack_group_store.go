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

// ErrAttackGroupReferenced indicates deletion would leave a dangling WAF reference.
var ErrAttackGroupReferenced = errors.New("attack protection group is referenced by a WAF flow")

// DeleteAttackGroup checks all flows while holding the target attack-group lock.
func DeleteAttackGroup(ctx context.Context, id uint, referenced func(string) (bool, error)) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if tx == nil {
			return db.ErrDatabaseNotInitialized
		}
		var group attackGroupRow
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id").Take(&group, id).Error; err != nil {
			return err
		}
		var flows []wafRuleGroupRow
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

func normalizeBlockThreshold(threshold uint) uint {
	if threshold == 0 {
		return DefaultAttackGroupBlockThreshold
	}
	return threshold
}

// ListAttackGroups returns all groups or only those matching ids.
func ListAttackGroups(ctx context.Context, ids []uint) ([]AttackGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []attackGroupRow
	if len(ids) != 0 {
		conn = conn.Where("id IN ?", ids)
	}
	err := conn.Order("id ASC").Find(&rows).Error
	groups := make([]AttackGroup, len(rows))
	for i, row := range rows {
		row.BlockThreshold = normalizeBlockThreshold(row.BlockThreshold)
		groups[i] = AttackGroup(row)
	}
	return groups, err
}

// SaveAttackGroup creates a group or updates one at group.ID.
func SaveAttackGroup(ctx context.Context, group *AttackGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	row := (*attackGroupRow)(group)
	if row.ID == 0 {
		if group.RuleOverrides == nil {
			group.RuleOverrides = map[string]string{}
		}
		row.BlockThreshold = normalizeBlockThreshold(row.BlockThreshold)
		return conn.Create(row).Error
	}
	fields := []string{"Name", "Levels", "UpdatedAt"}
	if group.RuleOverrides != nil {
		fields = append(fields, "RuleOverrides")
	}
	if group.BlockThreshold != 0 {
		fields = append(fields, "BlockThreshold")
	}
	result := conn.Model(row).Clauses(clause.Returning{}).Select(fields).Updates(row)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	row.BlockThreshold = normalizeBlockThreshold(row.BlockThreshold)
	return nil
}
