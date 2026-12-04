// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package store isolates WAF, attack-group, whitelist, and PoW persistence inside internal/controlplane/security.
package store

import (
	"context"
	"errors"
	"slices"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	colName    = "name"
	colEnabled = "enabled"
	colType    = "type"
	colGroupID = "rule_group_id"
	colRouteID = "proxy_route_id"

	wafSiteBatchSize = 500
)

// ErrWAFGroupGlobal identifies flows that cannot be managed through site bindings.
var ErrWAFGroupGlobal = errors.New("global WAF flow applies independently of site bindings")

// ListWAFRuleGroups returns all WAF rule groups ordered by global status and ID.
func ListWAFRuleGroups(ctx context.Context) ([]*model.OpenFlareWAFRuleGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var groups []*model.OpenFlareWAFRuleGroup
	if err := conn.Order("is_global desc").Order("id asc").Find(&groups).Error; err != nil {
		return nil, err
	}
	return groups, nil
}

// GetWAFRuleGroupByID returns a rule group by primary key.
func GetWAFRuleGroupByID(ctx context.Context, id uint) (*model.OpenFlareWAFRuleGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var group model.OpenFlareWAFRuleGroup
	if err := conn.First(&group, id).Error; err != nil {
		return nil, err
	}
	return &group, nil
}

// GetGlobalWAFRuleGroup returns the global rule group if present.
func GetGlobalWAFRuleGroup(ctx context.Context) (*model.OpenFlareWAFRuleGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var group model.OpenFlareWAFRuleGroup
	if err := conn.Where("is_global = ?", true).Order("id asc").First(&group).Error; err != nil {
		return nil, err
	}
	return &group, nil
}

// CreateWAFRuleGroup inserts a rule group.
func CreateWAFRuleGroup(ctx context.Context, group *model.OpenFlareWAFRuleGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create(group).Error
}

// UpdateWAFRuleGroup updates mutable rule group metadata fields.
func UpdateWAFRuleGroup(ctx context.Context, group *model.OpenFlareWAFRuleGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(&model.OpenFlareWAFRuleGroup{}).Where("id = ?", group.ID).Updates(map[string]any{
		colName:     group.Name,
		colEnabled:  group.Enabled,
		"is_global": group.IsGlobal,
	}).Error
}

// UpdateWAFRuleGraph atomically replaces a graph when revision matches the current stored revision.
func UpdateWAFRuleGraph(ctx context.Context, id uint, revision uint64, graph string, attackGroupIDs ...uint) (uint64, error) {
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if tx == nil {
			return db.ErrDatabaseNotInitialized
		}
		for _, groupID := range attackGroupIDs {
			var group model.OpenFlareAttackGroup
			if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).Select("id").Take(&group, groupID).Error; err != nil {
				return err
			}
		}
		result := tx.Model(&model.OpenFlareWAFRuleGroup{}).
			Where("id = ? AND revision = ?", id, revision).
			Updates(map[string]any{"graph": graph, "revision": gorm.Expr("revision + 1")})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return model.ErrWAFRuleRevisionConflict
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return revision + 1, nil
}

// SetWAFSiteRuleGroupInTx adds or removes one binding while the caller holds the target route lock in txCtx.
func SetWAFSiteRuleGroupInTx(txCtx context.Context, routeID, groupID uint, bind bool) error {
	tx := db.DB(txCtx)
	if tx == nil {
		return db.ErrDatabaseNotInitialized
	}
	var group model.OpenFlareWAFRuleGroup
	if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id", "is_global").Take(&group, groupID).Error; err != nil {
		return err
	}
	if group.IsGlobal {
		return ErrWAFGroupGlobal
	}
	if !bind {
		return tx.Where("proxy_route_id = ? AND rule_group_id = ?", routeID, groupID).Delete(&model.OpenFlareWAFRuleGroupBinding{}).Error
	}
	var bindings []model.OpenFlareWAFRuleGroupBinding
	if err := tx.Where("proxy_route_id = ?", routeID).Order("sequence DESC").Find(&bindings).Error; err != nil {
		return err
	}
	for _, binding := range bindings {
		if binding.RuleGroupID == groupID {
			return nil
		}
	}
	sequence := 0
	if len(bindings) > 0 {
		sequence = bindings[0].Sequence + 1
	}
	return insertWAFRuleGroupBindings(tx, []model.OpenFlareWAFRuleGroupBinding{{
		ProxyRouteID: routeID,
		RuleGroupID:  groupID,
		Sequence:     sequence,
	}})
}

// ListWAFIPGroups returns all IP groups ordered by type and ID.
func ListWAFIPGroups(ctx context.Context) ([]*model.OpenFlareWAFIPGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var groups []*model.OpenFlareWAFIPGroup
	if err := conn.Order("type asc").Order("id asc").Find(&groups).Error; err != nil {
		return nil, err
	}
	return groups, nil
}

// ListWAFIPGroupsByIDs returns IP groups matching the supplied IDs.
func ListWAFIPGroupsByIDs(ctx context.Context, ids []uint) ([]*model.OpenFlareWAFIPGroup, error) {
	if len(ids) == 0 {
		return []*model.OpenFlareWAFIPGroup{}, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var groups []*model.OpenFlareWAFIPGroup
	if err := conn.Where("id IN ?", ids).Find(&groups).Error; err != nil {
		return nil, err
	}
	return groups, nil
}

// GetWAFIPGroupByID returns one IP group by primary key.
func GetWAFIPGroupByID(ctx context.Context, id uint) (*model.OpenFlareWAFIPGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var group model.OpenFlareWAFIPGroup
	if err := conn.First(&group, id).Error; err != nil {
		return nil, err
	}
	return &group, nil
}

// CreateWAFIPGroup inserts an IP group.
func CreateWAFIPGroup(ctx context.Context, group *model.OpenFlareWAFIPGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create(group).Error
}

// UpdateWAFIPGroup updates mutable IP group fields.
func UpdateWAFIPGroup(ctx context.Context, group *model.OpenFlareWAFIPGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(&model.OpenFlareWAFIPGroup{}).Where("id = ?", group.ID).Updates(map[string]any{
		colName:                     group.Name,
		colType:                     group.Type,
		colEnabled:                  group.Enabled,
		"ip_list":                   group.IPList,
		"auto_config":               group.AutoConfig,
		"ext_ips":                   group.ExtIPs,
		"subscription_url":          group.SubscriptionURL,
		"subscription_format":       group.SubscriptionFormat,
		"subscription_mapping_rule": group.SubscriptionMappingRule,
		"sync_interval_minutes":     group.SyncIntervalMinutes,
		"next_sync_at":              group.NextSyncAt,
		"last_sync_status":          group.LastSyncStatus,
		"last_sync_message":         group.LastSyncMessage,
	}).Error
}

// ListDueWAFIPGroups returns enabled automatic or subscription IP groups due for synchronization.
func ListDueWAFIPGroups(ctx context.Context, now time.Time) ([]*model.OpenFlareWAFIPGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var groups []*model.OpenFlareWAFIPGroup
	err := conn.Where(
		"enabled = ? AND (type = ? OR (type = ? AND subscription_url <> '')) AND (next_sync_at IS NULL OR next_sync_at <= ?)",
		true, "automatic", "subscription", now,
	).Order("id asc").Find(&groups).Error
	return groups, err
}

// UpdateWAFIPGroupSyncResult persists IP group sync outcome fields.
func UpdateWAFIPGroupSyncResult(ctx context.Context, group *model.OpenFlareWAFIPGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(&model.OpenFlareWAFIPGroup{}).Where("id = ?", group.ID).Updates(map[string]any{
		"ip_list":             group.IPList,
		"ext_ips":             group.ExtIPs,
		"last_synced_at":      group.LastSyncedAt,
		"next_sync_at":        group.NextSyncAt,
		"last_sync_status":    group.LastSyncStatus,
		"last_sync_message":   group.LastSyncMessage,
		"subscription_format": group.SubscriptionFormat,
	}).Error
}

// DeleteWAFIPGroup deletes an IP group by ID.
func DeleteWAFIPGroup(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Delete(&model.OpenFlareWAFIPGroup{}, id).Error
}

// ListAllWAFRuleGroupBindings returns all rule group bindings ordered by sequence and ID.
func ListAllWAFRuleGroupBindings(ctx context.Context) ([]model.OpenFlareWAFRuleGroupBinding, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var bindings []model.OpenFlareWAFRuleGroupBinding
	if err := conn.Session(&gorm.Session{}).Order("sequence asc").Order("id asc").Find(&bindings).Error; err != nil {
		return nil, err
	}
	return bindings, nil
}

// ListWAFRuleGroupBoundRouteIDs lists proxy route IDs bound to groupID.
func ListWAFRuleGroupBoundRouteIDs(ctx context.Context, groupID uint) ([]uint, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var ids []uint
	if err := conn.Session(&gorm.Session{}).Model(&model.OpenFlareWAFRuleGroupBinding{}).
		Where(colGroupID+" = ?", groupID).Pluck(colRouteID, &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

// DeleteWAFRuleGroupSites removes groupID's bindings for routeIDs in bounded batches.
func DeleteWAFRuleGroupSites(ctx context.Context, groupID uint, routeIDs []uint) (int64, error) {
	var removed int64
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if tx == nil {
			return db.ErrDatabaseNotInitialized
		}
		for batch := range slices.Chunk(routeIDs, wafSiteBatchSize) {
			result := tx.Where("rule_group_id = ? AND proxy_route_id IN ?", groupID, batch).
				Delete(&model.OpenFlareWAFRuleGroupBinding{})
			if result.Error != nil {
				return result.Error
			}
			removed += result.RowsAffected
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}

// ListWAFRuleGroupBindingsByRouteID returns bindings for one proxy route in sequence order.
func ListWAFRuleGroupBindingsByRouteID(ctx context.Context, routeID uint) ([]model.OpenFlareWAFRuleGroupBinding, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var bindings []model.OpenFlareWAFRuleGroupBinding
	if err := conn.Where(colRouteID+" = ?", routeID).Order("sequence asc").Order("id asc").Find(&bindings).Error; err != nil {
		return nil, err
	}
	return bindings, nil
}

func syncWAFBindingIDSequence(tx *gorm.DB) error {
	if tx == nil || tx.Dialector.Name() != "postgres" { //nolint:staticcheck // QF1008: keep explicit Dialector field access
		return nil
	}
	return tx.Exec(`
		SELECT setval(
			pg_get_serial_sequence('of_waf_rule_group_bindings', 'id'),
			GREATEST(COALESCE((SELECT MAX(id) FROM of_waf_rule_group_bindings), 0), 1),
			COALESCE((SELECT MAX(id) FROM of_waf_rule_group_bindings), 0) > 0
		)
	`).Error
}

func insertWAFRuleGroupBindings(tx *gorm.DB, bindings []model.OpenFlareWAFRuleGroupBinding) error {
	if len(bindings) == 0 {
		return nil
	}
	if err := syncWAFBindingIDSequence(tx); err != nil {
		return err
	}
	return tx.Create(&bindings).Error
}

func replaceWAFBindings(ctx context.Context, column string, ownerID uint, targetIDs []uint, build func(index int, targetID uint) model.OpenFlareWAFRuleGroupBinding) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if tx == nil {
			return db.ErrDatabaseNotInitialized
		}
		if err := tx.Where(column+" = ?", ownerID).Delete(&model.OpenFlareWAFRuleGroupBinding{}).Error; err != nil {
			return err
		}
		bindings := make([]model.OpenFlareWAFRuleGroupBinding, 0, len(targetIDs))
		for index, targetID := range targetIDs {
			bindings = append(bindings, build(index, targetID))
		}
		return insertWAFRuleGroupBindings(tx, bindings)
	})
}

// ReplaceWAFRuleGroupBindings replaces all site bindings for a rule group.
func ReplaceWAFRuleGroupBindings(ctx context.Context, groupID uint, routeIDs []uint) error {
	return replaceWAFBindings(ctx, colGroupID, groupID, routeIDs, func(index int, routeID uint) model.OpenFlareWAFRuleGroupBinding {
		return model.OpenFlareWAFRuleGroupBinding{RuleGroupID: groupID, ProxyRouteID: routeID, Sequence: index}
	})
}

// ReplaceWAFSiteRuleGroupBindings replaces all rule group bindings for a proxy route.
func ReplaceWAFSiteRuleGroupBindings(ctx context.Context, routeID uint, groupIDs []uint) error {
	return replaceWAFBindings(ctx, colRouteID, routeID, groupIDs, func(index int, groupID uint) model.OpenFlareWAFRuleGroupBinding {
		return model.OpenFlareWAFRuleGroupBinding{RuleGroupID: groupID, ProxyRouteID: routeID, Sequence: index}
	})
}

// DeleteWAFRuleGroupWithBindings locks and deletes a rule group along with all its site bindings.
func DeleteWAFRuleGroupWithBindings(ctx context.Context, groupID uint) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if tx == nil {
			return db.ErrDatabaseNotInitialized
		}
		var group model.OpenFlareWAFRuleGroup
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id").Take(&group, groupID).Error; err != nil {
			return err
		}
		if err := tx.Where(colGroupID+" = ?", groupID).Delete(&model.OpenFlareWAFRuleGroupBinding{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.OpenFlareWAFRuleGroup{}, groupID).Error
	})
}
