// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package security owns WAF rule groups, bindings, IP groups, attack protection groups, whitelists, and PoW policies.
package security

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// WAFRuleGroup is the configuration of a rule graph.
type WAFRuleGroup = store.WAFRuleGroup // @name model.OpenFlareWAFRuleGroup

// WAFIPGroup holds the definition and sync state for an IP group.
type WAFIPGroup = store.WAFIPGroup // @name model.OpenFlareWAFIPGroup

// WAFRuleGroupBinding records one rule group's position in a site's flows.
type WAFRuleGroupBinding = store.WAFRuleGroupBinding // @name model.OpenFlareWAFRuleGroupBinding

// ErrWAFRuleRevisionConflict indicates that the graph has changed since it was read.
var ErrWAFRuleRevisionConflict = store.ErrWAFRuleRevisionConflict

// ErrWAFGroupGlobal identifies flows that cannot be managed through site bindings.
var ErrWAFGroupGlobal = store.ErrWAFGroupGlobal

// ListWAFRuleGroups returns all WAF rule groups.
func ListWAFRuleGroups(ctx context.Context) ([]*WAFRuleGroup, error) {
	return store.ListWAFRuleGroups(ctx)
}

// WAFFlowNodeMeta describes one node's display metadata inside a WAF rule graph.
type WAFFlowNodeMeta struct {
	Type  string
	Label string
}

// WAFFlowMeta describes a WAF rule group's name and indexed node metadata.
type WAFFlowMeta struct {
	Name  string
	Nodes map[string]WAFFlowNodeMeta
}

// ResolveWAFFlowMeta resolves rule group names and node labels/types for the supplied flow IDs.
func ResolveWAFFlowMeta(ctx context.Context, flowIDs []uint) (map[uint]WAFFlowMeta, error) {
	unique := make([]uint, 0, len(flowIDs))
	seen := make(map[uint]struct{}, len(flowIDs))
	for _, id := range flowIDs {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return map[uint]WAFFlowMeta{}, nil
	}
	summaries, err := store.ListWAFRuleGroupSummariesByIDs(ctx, unique)
	if err != nil {
		return nil, err
	}
	result := make(map[uint]WAFFlowMeta, len(summaries))
	for _, summary := range summaries {
		meta := WAFFlowMeta{Name: summary.Name}
		if raw := strings.TrimSpace(summary.Graph); raw != "" {
			var parsed struct {
				Nodes []struct {
					ID    string `json:"id"`
					Type  string `json:"type"`
					Label string `json:"label"`
				} `json:"nodes"`
			}
			if json.Unmarshal([]byte(raw), &parsed) == nil && len(parsed.Nodes) > 0 {
				meta.Nodes = make(map[string]WAFFlowNodeMeta, len(parsed.Nodes))
				for _, node := range parsed.Nodes {
					id := strings.TrimSpace(node.ID)
					if id == "" {
						continue
					}
					meta.Nodes[id] = WAFFlowNodeMeta{
						Type:  strings.TrimSpace(node.Type),
						Label: strings.TrimSpace(node.Label),
					}
				}
			}
		}
		result[summary.ID] = meta
	}
	return result, nil
}

// GetWAFRuleGroupByID returns a rule group by primary key.
func GetWAFRuleGroupByID(ctx context.Context, id uint) (*WAFRuleGroup, error) {
	return store.GetWAFRuleGroupByID(ctx, id)
}

// GetGlobalWAFRuleGroup returns the global rule group if present.
func GetGlobalWAFRuleGroup(ctx context.Context) (*WAFRuleGroup, error) {
	return store.GetGlobalWAFRuleGroup(ctx)
}

// CreateWAFRuleGroup inserts a rule group.
func CreateWAFRuleGroup(ctx context.Context, group *WAFRuleGroup) error {
	return store.CreateWAFRuleGroup(ctx, group)
}

// UpdateWAFRuleGroup updates mutable rule group metadata fields.
func UpdateWAFRuleGroup(ctx context.Context, group *WAFRuleGroup) error {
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

// DecodeWAFIPList reads stored members in their original order.
func DecodeWAFIPList(raw string) ([]string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return []string{}, nil
	}
	// Writers store compact JSON. Use its separators only as a capacity
	// hint; json.Unmarshal still handles whitespace, escapes and errors.
	var items []string
	if separators := strings.Count(text, `","`); separators > 0 {
		items = make([]string, 0, separators+1)
	}
	if err := json.Unmarshal([]byte(text), &items); err != nil {
		return nil, err
	}
	return items, nil
}

// ListWAFIPGroups returns all IP groups.
func ListWAFIPGroups(ctx context.Context) ([]*WAFIPGroup, error) {
	return store.ListWAFIPGroups(ctx)
}

// RuntimeIPGroup is the IP group projection shared by site publication and heartbeats.
type RuntimeIPGroup = store.RuntimeIPGroup

// ListRuntimeIPGroups returns referenced groups in ID order.
func ListRuntimeIPGroups(ctx context.Context, ids []uint) ([]RuntimeIPGroup, error) {
	return store.ListRuntimeIPGroups(ctx, ids)
}

// RiskGroupKey identifies the built-in high-risk IP group synced from IP profile scores.
const RiskGroupKey = store.RiskGroupKey

// RiskIPGroup returns the built-in risk group, independent of its display name.
func RiskIPGroup(ctx context.Context) (*WAFIPGroup, error) {
	return store.RiskIPGroup(ctx)
}

// GetWAFIPGroupByID returns one IP group by primary key.
func GetWAFIPGroupByID(ctx context.Context, id uint) (*WAFIPGroup, error) {
	return store.GetWAFIPGroupByID(ctx, id)
}

// CreateWAFIPGroup inserts an IP group.
func CreateWAFIPGroup(ctx context.Context, group *WAFIPGroup) error {
	return store.CreateWAFIPGroup(ctx, group)
}

// UpdateWAFIPGroup updates mutable IP group fields.
func UpdateWAFIPGroup(ctx context.Context, group *WAFIPGroup) error {
	return store.UpdateWAFIPGroup(ctx, group)
}

// ListDueWAFIPGroups returns enabled automatic/subscription IP groups due for sync.
func ListDueWAFIPGroups(ctx context.Context, now time.Time) ([]*WAFIPGroup, error) {
	return store.ListDueWAFIPGroups(ctx, now)
}

// ListEnabledCustomAutomaticWAFIPGroups returns enabled custom automatic IP groups with tracked members.
func ListEnabledCustomAutomaticWAFIPGroups(ctx context.Context) ([]*WAFIPGroup, error) {
	return store.ListEnabledCustomAutomaticWAFIPGroups(ctx)
}

// UpdateWAFIPGroupMembers updates only ip_list and ext_ips when the group has not changed concurrently.
func UpdateWAFIPGroupMembers(ctx context.Context, group *WAFIPGroup) (bool, error) {
	return store.UpdateWAFIPGroupMembers(ctx, group)
}

// UpdateWAFIPGroupSyncResult returns false when a newer group state superseded the sync.
func UpdateWAFIPGroupSyncResult(ctx context.Context, group *WAFIPGroup) (bool, error) {
	return store.UpdateWAFIPGroupSyncResult(ctx, group)
}

// DeleteWAFIPGroup removes an IP group.
func DeleteWAFIPGroup(ctx context.Context, id uint) error {
	return store.DeleteWAFIPGroup(ctx, id)
}

// ListWAFRuleGroupBindings returns bindings to existing proxy routes.
func ListWAFRuleGroupBindings(ctx context.Context) ([]WAFRuleGroupBinding, error) {
	var filtered []WAFRuleGroupBinding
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
			filtered = []WAFRuleGroupBinding{}
			return nil
		}
		active := make(map[uint]struct{}, len(routeIDs))
		for _, id := range routeIDs {
			active[id] = struct{}{}
		}
		filtered = make([]WAFRuleGroupBinding, 0, len(bindings))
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
func ListWAFRuleGroupSites(ctx context.Context, groupID uint, global bool) ([]*cpsite.ProxyRoute, error) {
	var routes []*cpsite.ProxyRoute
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
func ListWAFRuleGroupBindingsByRouteID(ctx context.Context, routeID uint) ([]WAFRuleGroupBinding, error) {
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
