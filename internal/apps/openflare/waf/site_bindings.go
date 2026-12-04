// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package waf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// SiteRuleGroupsView is the site-level WAF binding view.
type SiteRuleGroupsView struct {
	RouteID           uint       `json:"route_id"`
	GlobalRuleGroup   *RuleView  `json:"global_rule_group"`
	RuleGroups        []RuleView `json:"rule_groups"`
	AppliedRuleGroups []RuleView `json:"applied_rule_groups"`
	AppliedIDs        []uint     `json:"applied_ids"`
}

// IDsRequest carries a list of numeric ids.
type IDsRequest struct {
	IDs []uint `json:"ids"`
}

// GetSiteRuleGroups returns WAF rule groups for a proxy route.
func GetSiteRuleGroups(ctx context.Context, routeID uint) (*SiteRuleGroupsView, error) {
	if _, err := cpsite.GetOriginProxyRouteByID(ctx, routeID); err != nil {
		return nil, err
	}
	groups, err := ListRules(ctx)
	if err != nil {
		return nil, err
	}
	appliedIDs, err := ListSiteRuleGroupIDs(ctx, routeID)
	if err != nil {
		return nil, err
	}
	var global *RuleView
	custom := make([]RuleView, 0, len(groups))
	applied := make([]RuleView, 0, len(appliedIDs))
	groupByID := make(map[uint]RuleView, len(groups))
	for index := range groups {
		group := groups[index]
		if group.IsGlobal {
			item := group
			global = &item
			continue
		}
		custom = append(custom, group)
		groupByID[group.ID] = group
	}
	for _, id := range appliedIDs {
		if group, ok := groupByID[id]; ok {
			applied = append(applied, group)
		}
	}
	return &SiteRuleGroupsView{
		RouteID:           routeID,
		GlobalRuleGroup:   global,
		RuleGroups:        custom,
		AppliedRuleGroups: applied,
		AppliedIDs:        appliedIDs,
	}, nil
}

// ReplaceSiteRuleGroups replaces rule group bindings for a proxy route.
func ReplaceSiteRuleGroups(ctx context.Context, routeID uint, groupIDs []uint) (*SiteRuleGroupsView, error) {
	if _, err := cpsite.GetOriginProxyRouteByID(ctx, routeID); err != nil {
		return nil, err
	}
	normalized, err := normalizeRuleGroupIDs(ctx, groupIDs)
	if err != nil {
		return nil, &RuleValidationError{Err: err}
	}
	if err = cpsecurity.ReplaceWAFSiteRuleGroupBindings(ctx, routeID, normalized); err != nil {
		return nil, err
	}
	return GetSiteRuleGroups(ctx, routeID)
}

// ListSiteRuleGroupIDs returns rule group ids bound to a proxy route.
func ListSiteRuleGroupIDs(ctx context.Context, routeID uint) ([]uint, error) {
	bindings, err := cpsecurity.ListWAFRuleGroupBindingsByRouteID(ctx, routeID)
	if err != nil {
		return nil, err
	}
	ids := make([]uint, 0, len(bindings))
	for _, binding := range bindings {
		ids = append(ids, binding.RuleGroupID)
	}
	return ids, nil
}

// EnsureDefaultRuleGroup ensures the global WAF rule group exists.
func EnsureDefaultRuleGroup(ctx context.Context) error {
	_, err := cpsecurity.GetGlobalWAFRuleGroup(ctx)
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	graph, marshalErr := json.Marshal(DefaultRuleGraph())
	if marshalErr != nil {
		return marshalErr
	}
	group := &model.OpenFlareWAFRuleGroup{
		Name: "Global rule group", Enabled: true, IsGlobal: true, Graph: string(graph), Revision: 1,
	}
	return cpsecurity.CreateWAFRuleGroup(ctx, group)
}

func loadRuleGroupBindings(ctx context.Context) (map[uint][]uint, error) {
	bindings, err := cpsecurity.ListWAFRuleGroupBindings(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[uint][]uint, len(bindings))
	for _, binding := range bindings {
		result[binding.RuleGroupID] = append(result[binding.RuleGroupID], binding.ProxyRouteID)
	}
	return result, nil
}

func normalizeRuleGroupIDs(ctx context.Context, groupIDs []uint) ([]uint, error) {
	normalized := uniqueUintIDsInOrder(groupIDs)
	for _, groupID := range normalized {
		group, err := cpsecurity.GetWAFRuleGroupByID(ctx, groupID)
		if err != nil {
			return nil, fmt.Errorf("WAF rule group %d was not found", groupID)
		}
		if group.IsGlobal {
			return nil, errors.New("global WAF rule groups do not require manual binding")
		}
	}
	return normalized, nil
}

func uniqueUintIDsInOrder(ids []uint) []uint {
	seen := make(map[uint]struct{}, len(ids))
	result := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result
}
