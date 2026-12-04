// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package security owns WAF rule groups, bindings, IP groups, attack protection groups, whitelists, and PoW policies.
package security

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// ErrWAFGroupGlobal identifies flows that cannot be managed through site bindings.
var ErrWAFGroupGlobal = store.ErrWAFGroupGlobal

// ListWAFRuleGroups returns all WAF rule groups.
func ListWAFRuleGroups(ctx context.Context) ([]*model.OpenFlareWAFRuleGroup, error) {
	return store.ListWAFRuleGroups(ctx)
}

// GetWAFRuleGroupByID returns a rule group by primary key.
func GetWAFRuleGroupByID(ctx context.Context, id uint) (*model.OpenFlareWAFRuleGroup, error) {
	return store.GetWAFRuleGroupByID(ctx, id)
}

// GetGlobalWAFRuleGroup returns the global rule group if present.
func GetGlobalWAFRuleGroup(ctx context.Context) (*model.OpenFlareWAFRuleGroup, error) {
	return store.GetGlobalWAFRuleGroup(ctx)
}

// CreateWAFRuleGroup inserts a rule group.
func CreateWAFRuleGroup(ctx context.Context, group *model.OpenFlareWAFRuleGroup) error {
	return store.CreateWAFRuleGroup(ctx, group)
}

// UpdateWAFRuleGroup updates mutable rule group metadata fields.
func UpdateWAFRuleGroup(ctx context.Context, group *model.OpenFlareWAFRuleGroup) error {
	return store.UpdateWAFRuleGroup(ctx, group)
}

// UpdateWAFRuleGraph atomically replaces a graph when revision matches the current stored revision.
func UpdateWAFRuleGraph(ctx context.Context, id uint, revision uint64, graph string, attackGroupIDs ...uint) (uint64, error) {
	return store.UpdateWAFRuleGraph(ctx, id, revision, graph, attackGroupIDs...)
}

// SetWAFSiteRuleGroup adds or removes one binding inside a route-locked transaction, preserving the order of other flows.
func SetWAFSiteRuleGroup(ctx context.Context, routeID, groupID uint, bind bool) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if _, err := cpsite.LockRoute(txCtx, routeID); err != nil {
			return err
		}
		return store.SetWAFSiteRuleGroupInTx(txCtx, routeID, groupID, bind)
	})
}

// ListWAFIPGroups returns all IP groups.
func ListWAFIPGroups(ctx context.Context) ([]*model.OpenFlareWAFIPGroup, error) {
	return store.ListWAFIPGroups(ctx)
}

// ListWAFIPGroupsByIDs returns IP groups matching ids.
func ListWAFIPGroupsByIDs(ctx context.Context, ids []uint) ([]*model.OpenFlareWAFIPGroup, error) {
	return store.ListWAFIPGroupsByIDs(ctx, ids)
}

// GetWAFIPGroupByID returns one IP group by primary key.
func GetWAFIPGroupByID(ctx context.Context, id uint) (*model.OpenFlareWAFIPGroup, error) {
	return store.GetWAFIPGroupByID(ctx, id)
}

// CreateWAFIPGroup inserts an IP group.
func CreateWAFIPGroup(ctx context.Context, group *model.OpenFlareWAFIPGroup) error {
	return store.CreateWAFIPGroup(ctx, group)
}

// UpdateWAFIPGroup updates mutable IP group fields.
func UpdateWAFIPGroup(ctx context.Context, group *model.OpenFlareWAFIPGroup) error {
	return store.UpdateWAFIPGroup(ctx, group)
}

// ListDueWAFIPGroups returns enabled automatic/subscription IP groups due for sync.
func ListDueWAFIPGroups(ctx context.Context, now time.Time) ([]*model.OpenFlareWAFIPGroup, error) {
	return store.ListDueWAFIPGroups(ctx, now)
}

// UpdateWAFIPGroupSyncResult persists IP group sync outcome fields.
func UpdateWAFIPGroupSyncResult(ctx context.Context, group *model.OpenFlareWAFIPGroup) error {
	return store.UpdateWAFIPGroupSyncResult(ctx, group)
}

// DeleteWAFIPGroup removes an IP group.
func DeleteWAFIPGroup(ctx context.Context, id uint) error {
	return store.DeleteWAFIPGroup(ctx, id)
}

// ListWAFRuleGroupBindings returns bindings to existing proxy routes.
func ListWAFRuleGroupBindings(ctx context.Context) ([]model.OpenFlareWAFRuleGroupBinding, error) {
	var filtered []model.OpenFlareWAFRuleGroupBinding
	err := db.WithinReadSnapshot(ctx, func(txCtx context.Context) error {
		routeIDs, err := cpsite.ListAllRouteIDs(txCtx)
		if err != nil {
			return err
		}
		bindings, err := store.ListAllWAFRuleGroupBindings(txCtx)
		if err != nil {
			return err
		}
		if len(routeIDs) == 0 || len(bindings) == 0 {
			filtered = []model.OpenFlareWAFRuleGroupBinding{}
			return nil
		}
		active := make(map[uint]struct{}, len(routeIDs))
		for _, id := range routeIDs {
			active[id] = struct{}{}
		}
		filtered = make([]model.OpenFlareWAFRuleGroupBinding, 0, len(bindings))
		for _, binding := range bindings {
			if _, ok := active[binding.ProxyRouteID]; ok {
				filtered = append(filtered, binding)
			}
		}
		return nil
	})
	return filtered, err
}

// ListWAFRuleGroupSites returns proxy routes in the rule group's scope.
func ListWAFRuleGroupSites(ctx context.Context, groupID uint, global bool) ([]model.ProxyRoute, error) {
	var routes []model.ProxyRoute
	err := db.WithinReadSnapshot(ctx, func(txCtx context.Context) error {
		if global {
			var listErr error
			routes, listErr = cpsite.ListRoutesSummaryWithDomains(txCtx, nil, true)
			return listErr
		}
		routeIDs, err := store.ListWAFRuleGroupBoundRouteIDs(txCtx, groupID)
		if err != nil {
			return err
		}
		routes, err = cpsite.ListRoutesSummaryWithDomains(txCtx, routeIDs, false)
		return err
	})
	return routes, err
}

// DeleteWAFRuleGroupSites removes one group's bindings to the selected routes.
func DeleteWAFRuleGroupSites(ctx context.Context, groupID uint, routeIDs []uint) (int64, error) {
	return store.DeleteWAFRuleGroupSites(ctx, groupID, routeIDs)
}

// ListWAFRuleGroupBindingsByRouteID returns bindings for a proxy route.
func ListWAFRuleGroupBindingsByRouteID(ctx context.Context, routeID uint) ([]model.OpenFlareWAFRuleGroupBinding, error) {
	return store.ListWAFRuleGroupBindingsByRouteID(ctx, routeID)
}

// ReplaceWAFRuleGroupBindings replaces bindings for a rule group.
func ReplaceWAFRuleGroupBindings(ctx context.Context, groupID uint, routeIDs []uint) error {
	return store.ReplaceWAFRuleGroupBindings(ctx, groupID, routeIDs)
}

// ReplaceWAFSiteRuleGroupBindings replaces bindings for a proxy route.
func ReplaceWAFSiteRuleGroupBindings(ctx context.Context, routeID uint, groupIDs []uint) error {
	return store.ReplaceWAFSiteRuleGroupBindings(ctx, routeID, groupIDs)
}

// DeleteWAFRuleGroupWithBindings removes a rule group and its bindings atomically.
func DeleteWAFRuleGroupWithBindings(ctx context.Context, groupID uint) error {
	return store.DeleteWAFRuleGroupWithBindings(ctx, groupID)
}
