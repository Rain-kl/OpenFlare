// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store isolates WAF, attack-group, whitelist, and PoW persistence inside internal/controlplane/security.
package store

import (
	"context"
	"errors"
	"slices"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	colName    = "name"
	colEnabled = "enabled"
	colType    = "type"
	colGroupID = "rule_group_id"
	colRouteID = "proxy_route_id"
	colIPList  = "ip_list"
	colExtIPs  = "ext_ips"

	wafSiteBatchSize = 500
)

// ErrWAFGroupGlobal identifies flows that cannot be managed through site bindings.
var ErrWAFGroupGlobal = errors.New("global WAF flow applies independently of site bindings")

// WAFRuleGroupSummary is a minimal read projection of a rule group's name and graph.
type WAFRuleGroupSummary struct {
	ID    uint
	Name  string
	Graph string
}

// ListWAFRuleGroups returns all WAF rule groups ordered by global status and ID.
func ListWAFRuleGroups(ctx context.Context) ([]*WAFRuleGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var groups []*WAFRuleGroup
	if err := conn.Model(&wafRuleGroupRow{}).Order("is_global desc").Order("id asc").Find(&groups).Error; err != nil {
		return nil, err
	}
	return groups, nil
}

// ListWAFRuleGroupSummariesByIDs returns name and raw graph for the supplied rule group IDs.
func ListWAFRuleGroupSummariesByIDs(ctx context.Context, ids []uint) ([]WAFRuleGroupSummary, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []WAFRuleGroupSummary
	err := conn.Model(&wafRuleGroupRow{}).Select("id", "name", "graph").Where("id IN ?", ids).Find(&rows).Error
	return rows, err
}

// GetWAFRuleGroupByID returns a rule group by primary key.
func GetWAFRuleGroupByID(ctx context.Context, id uint) (*WAFRuleGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var group WAFRuleGroup
	if err := conn.Model(&wafRuleGroupRow{}).First(&group, id).Error; err != nil {
		return nil, err
	}
	return &group, nil
}

// GetGlobalWAFRuleGroup returns the global rule group if present.
func GetGlobalWAFRuleGroup(ctx context.Context) (*WAFRuleGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var group WAFRuleGroup
	if err := conn.Model(&wafRuleGroupRow{}).Where("is_global = ?", true).Order("id asc").First(&group).Error; err != nil {
		return nil, err
	}
	return &group, nil
}

// CreateWAFRuleGroup inserts a rule group.
func CreateWAFRuleGroup(ctx context.Context, group *WAFRuleGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create((*wafRuleGroupRow)(group)).Error
}

// UpdateWAFRuleGroup updates mutable rule group metadata fields.
func UpdateWAFRuleGroup(ctx context.Context, group *WAFRuleGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(&wafRuleGroupRow{}).Where("id = ?", group.ID).Updates(map[string]any{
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
			var group attackGroupRow
			if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).Select("id").Take(&group, groupID).Error; err != nil {
				return err
			}
		}
		result := tx.Model(&wafRuleGroupRow{}).
			Where("id = ? AND revision = ?", id, revision).
			Updates(map[string]any{"graph": graph, "revision": gorm.Expr("revision + 1")})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrWAFRuleRevisionConflict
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
	var group wafRuleGroupRow
	if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id", "is_global").Take(&group, groupID).Error; err != nil {
		return err
	}
	if group.IsGlobal {
		return ErrWAFGroupGlobal
	}
	if !bind {
		return tx.Where("proxy_route_id = ? AND rule_group_id = ?", routeID, groupID).Delete(&wafBindingRow{}).Error
	}
	var bindings []wafBindingRow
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
	return insertWAFRuleGroupBindings(tx, []wafBindingRow{{
		ProxyRouteID: routeID,
		RuleGroupID:  groupID,
		Sequence:     sequence,
	}})
}

// ListWAFIPGroups returns all IP groups ordered by type and ID.
func ListWAFIPGroups(ctx context.Context) ([]*WAFIPGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var groups []*WAFIPGroup
	if err := conn.Model(&wafIPGroupRow{}).Order("type asc").Order("id asc").Find(&groups).Error; err != nil {
		return nil, err
	}
	return groups, nil
}

// EnabledIPGroupMembers returns only the fields needed to label observed IPs.
func EnabledIPGroupMembers(ctx context.Context) ([]WAFIPGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var groups []WAFIPGroup
	err := conn.Model(&wafIPGroupRow{}).Select("id", "name", "ip_list").
		Where("enabled = ?", true).Order("id").Find(&groups).Error
	return groups, err
}

// RuntimeIPGroup contains exactly the inputs to the published IP group.
type RuntimeIPGroup struct {
	ID      uint
	Name    string
	Type    string
	Enabled bool
	IPList  string
}

// ListRuntimeIPGroups returns referenced groups in ID order.
func ListRuntimeIPGroups(ctx context.Context, ids []uint) ([]RuntimeIPGroup, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var groups []RuntimeIPGroup
	err := conn.Model(&wafIPGroupRow{}).Select("id", "name", "type", "enabled", "ip_list").
		Where("id IN ?", ids).Order("id").Find(&groups).Error
	return groups, err
}

// RiskGroupKey identifies the built-in high-risk IP group synced from IP profile scores.
const RiskGroupKey = "high_risk"

// RiskIPGroup reads the assessment policy without loading unrelated subscriptions.
func RiskIPGroup(ctx context.Context) (*WAFIPGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var group WAFIPGroup
	err := conn.Model(&wafIPGroupRow{}).Where("builtin_key = ?", RiskGroupKey).First(&group).Error
	return &group, err
}

// GetWAFIPGroupByID returns one IP group by primary key.
func GetWAFIPGroupByID(ctx context.Context, id uint) (*WAFIPGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var group WAFIPGroup
	if err := conn.Model(&wafIPGroupRow{}).First(&group, id).Error; err != nil {
		return nil, err
	}
	return &group, nil
}

// CreateWAFIPGroup inserts an IP group.
func CreateWAFIPGroup(ctx context.Context, group *WAFIPGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create((*wafIPGroupRow)(group)).Error
}

// UpdateWAFIPGroup updates mutable IP group fields.
func UpdateWAFIPGroup(ctx context.Context, group *WAFIPGroup) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	query := conn.Model(&wafIPGroupRow{}).Where("id = ?", group.ID)
	if group.BuiltinKey == RiskGroupKey {
		// Policy change (enabled or threshold) clears stale members and makes the group due on the next tick.
		res := conn.Model(&wafIPGroupRow{}).Where("id = ? AND (enabled <> ? OR auto_config <> ?)", group.ID, group.Enabled, group.AutoConfig).
			Select("Enabled", "AutoConfig", "SyncIntervalMinutes", "IPList", "ExtIPs", "LastSyncedAt", "NextSyncAt", "LastSyncStatus", "LastSyncMessage").
			Updates(wafIPGroupRow{
				Enabled:             group.Enabled,
				AutoConfig:          group.AutoConfig,
				SyncIntervalMinutes: group.SyncIntervalMinutes,
				IPList:              "[]",
				ExtIPs:              "[]",
			})
		if res.Error != nil || res.RowsAffected > 0 {
			return res.Error
		}
		// Schedule-only change preserves current members and makes the group due on the next tick.
		return conn.Model(&wafIPGroupRow{}).Where("id = ? AND sync_interval_minutes <> ?", group.ID, group.SyncIntervalMinutes).
			Select("SyncIntervalMinutes", "NextSyncAt").
			Updates(wafIPGroupRow{SyncIntervalMinutes: group.SyncIntervalMinutes}).Error
	}
	if group.BuiltinKey != "" {
		// Official subscriptions only expose scheduling controls. A changed
		// schedule is due on the next tick; never write back old members.
		return query.Where("(enabled <> ? OR sync_interval_minutes <> ?)", group.Enabled, group.SyncIntervalMinutes).
			Select("Enabled", "SyncIntervalMinutes", "NextSyncAt").
			Updates(wafIPGroupRow{Enabled: group.Enabled, SyncIntervalMinutes: group.SyncIntervalMinutes}).Error
	}
	return query.Updates(map[string]any{
		colName:                     group.Name,
		colType:                     group.Type,
		colEnabled:                  group.Enabled,
		colIPList:                   group.IPList,
		"auto_config":               group.AutoConfig,
		colExtIPs:                   group.ExtIPs,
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
func ListDueWAFIPGroups(ctx context.Context, now time.Time) ([]*WAFIPGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var groups []*WAFIPGroup
	err := conn.Model(&wafIPGroupRow{}).Where(
		"enabled = ? AND (type = ? OR (type = ? AND subscription_url <> '')) AND (next_sync_at IS NULL OR next_sync_at <= ?)",
		true, "automatic", "subscription", now,
	).Order("id asc").Find(&groups).Error
	return groups, err
}

// ListEnabledCustomAutomaticWAFIPGroups returns enabled custom automatic IP groups that currently hold tracked member entries.
func ListEnabledCustomAutomaticWAFIPGroups(ctx context.Context) ([]*WAFIPGroup, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var groups []*WAFIPGroup
	err := conn.Model(&wafIPGroupRow{}).Where(
		"enabled = ? AND type = ? AND builtin_key = '' AND ext_ips <> '[]'",
		true, "automatic",
	).Order("id asc").Find(&groups).Error
	return groups, err
}

func withCustomGroupOptimisticLock(conn, query *gorm.DB, updatedAt time.Time) *gorm.DB {
	if conn.Name() == "sqlite" && updatedAt.Nanosecond() == 0 {
		// SQLite CURRENT_TIMESTAMP on imports uses plain UTC seconds, while
		// application writes include the offset. Match only that exact second.
		return query.Where("updated_at IN (?, ?)", updatedAt, updatedAt.UTC().Format(time.DateTime))
	}
	// The administrator can edit a custom source, members or type mid-fetch.
	return query.Where("updated_at = ?", updatedAt)
}

// UpdateWAFIPGroupMembers updates only ip_list and ext_ips when the group's updated_at still matches.
func UpdateWAFIPGroupMembers(ctx context.Context, group *WAFIPGroup) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	if group == nil {
		return false, errors.New("waf ip group is nil")
	}
	query := withCustomGroupOptimisticLock(conn, conn.Model(&wafIPGroupRow{}).Where("id = ?", group.ID), group.UpdatedAt)
	result := query.Updates(map[string]any{
		colIPList: group.IPList,
		colExtIPs: group.ExtIPs,
	})
	return result.RowsAffected != 0, result.Error
}

// UpdateWAFIPGroupSyncResult returns false when a newer group state superseded the sync.
func UpdateWAFIPGroupSyncResult(ctx context.Context, group *WAFIPGroup) (bool, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	query := conn.Model(&wafIPGroupRow{}).Where("id = ?", group.ID)
	if group.BuiltinKey != "" {
		// Do not let an older sync or a previous policy replace a newer snapshot.
		query = query.Where("enabled = ? AND auto_config = ? AND sync_interval_minutes = ? AND (last_synced_at IS NULL OR last_synced_at < ?)",
			true, group.AutoConfig, group.SyncIntervalMinutes, group.LastSyncedAt)
	} else {
		query = withCustomGroupOptimisticLock(conn, query, group.UpdatedAt)
	}
	if group.LastSyncStatus == "failed" {
		query = query.Omit(colIPList, colExtIPs)
	}
	result := query.Updates(map[string]any{
		colIPList:           group.IPList,
		colExtIPs:           group.ExtIPs,
		"last_synced_at":    group.LastSyncedAt,
		"next_sync_at":      group.NextSyncAt,
		"last_sync_status":  group.LastSyncStatus,
		"last_sync_message": group.LastSyncMessage,
	})
	return result.RowsAffected != 0, result.Error
}

// DeleteWAFIPGroup deletes an IP group by ID.
func DeleteWAFIPGroup(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Delete(&wafIPGroupRow{}, id).Error
}

// ListAllWAFRuleGroupBindings returns all rule group bindings ordered by sequence and ID.
func ListAllWAFRuleGroupBindings(ctx context.Context) ([]WAFRuleGroupBinding, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var bindings []WAFRuleGroupBinding
	if err := conn.Session(&gorm.Session{}).Model(&wafBindingRow{}).Order("sequence asc").Order("id asc").Find(&bindings).Error; err != nil {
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
	if err := conn.Session(&gorm.Session{}).Model(&wafBindingRow{}).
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
				Delete(&wafBindingRow{})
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
func ListWAFRuleGroupBindingsByRouteID(ctx context.Context, routeID uint) ([]WAFRuleGroupBinding, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var bindings []WAFRuleGroupBinding
	if err := conn.Model(&wafBindingRow{}).Where(colRouteID+" = ?", routeID).Order("sequence asc").Order("id asc").Find(&bindings).Error; err != nil {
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

func insertWAFRuleGroupBindings(tx *gorm.DB, bindings []wafBindingRow) error {
	if len(bindings) == 0 {
		return nil
	}
	if err := syncWAFBindingIDSequence(tx); err != nil {
		return err
	}
	return tx.Create(&bindings).Error
}

func replaceWAFBindings(ctx context.Context, column string, ownerID uint, targetIDs []uint, build func(index int, targetID uint) wafBindingRow) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if tx == nil {
			return db.ErrDatabaseNotInitialized
		}
		if err := tx.Where(column+" = ?", ownerID).Delete(&wafBindingRow{}).Error; err != nil {
			return err
		}
		bindings := make([]wafBindingRow, 0, len(targetIDs))
		for index, targetID := range targetIDs {
			bindings = append(bindings, build(index, targetID))
		}
		return insertWAFRuleGroupBindings(tx, bindings)
	})
}

// ReplaceWAFRuleGroupBindings replaces all site bindings for a rule group.
func ReplaceWAFRuleGroupBindings(ctx context.Context, groupID uint, routeIDs []uint) error {
	return replaceWAFBindings(ctx, colGroupID, groupID, routeIDs, func(index int, routeID uint) wafBindingRow {
		return wafBindingRow{RuleGroupID: groupID, ProxyRouteID: routeID, Sequence: index}
	})
}

// ReplaceWAFSiteRuleGroupBindings replaces all rule group bindings for a proxy route.
func ReplaceWAFSiteRuleGroupBindings(ctx context.Context, routeID uint, groupIDs []uint) error {
	return replaceWAFBindings(ctx, colRouteID, routeID, groupIDs, func(index int, groupID uint) wafBindingRow {
		return wafBindingRow{RuleGroupID: groupID, ProxyRouteID: routeID, Sequence: index}
	})
}

// DeleteWAFRuleGroupWithBindings locks and deletes a rule group along with all its site bindings.
func DeleteWAFRuleGroupWithBindings(ctx context.Context, groupID uint) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		tx := db.DB(txCtx)
		if tx == nil {
			return db.ErrDatabaseNotInitialized
		}
		var group wafRuleGroupRow
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id").Take(&group, groupID).Error; err != nil {
			return err
		}
		if err := tx.Where(colGroupID+" = ?", groupID).Delete(&wafBindingRow{}).Error; err != nil {
			return err
		}
		return tx.Delete(&wafRuleGroupRow{}, groupID).Error
	})
}
