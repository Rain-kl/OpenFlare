// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package waf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"gorm.io/gorm"
)

const wafIPGroupChecksumHexLength = 64

// CompiledRuleGroup contains a validated rule graph for Edge.
type CompiledRuleGroup struct {
	ID       uint             `json:"id"`
	Name     string           `json:"name"`
	Enabled  bool             `json:"enabled"`
	IsGlobal bool             `json:"is_global"`
	Graph    RuntimeRuleGraph `json:"graph"`
}

// CompiledSiteSnapshot is the WAF payload for the current site bindings.
type CompiledSiteSnapshot struct {
	RuleGroups       []CompiledRuleGroup            `json:"rule_groups"`
	IPGroups         []edgeconfig.WAFIPGroup        `json:"ip_groups,omitempty"`
	Bindings         []edgeconfig.WAFBinding        `json:"bindings"`
	RequestWhitelist []edgeconfig.WAFWhitelistEntry `json:"request_whitelist,omitempty"`
}

// CompileSiteSnapshot resolves WAF policies, rule ordering and referenced IP groups.
func CompileSiteSnapshot(ctx context.Context, routes []edgeconfig.WAFBinding) (CompiledSiteSnapshot, error) {
	groups, err := repository.ListOpenFlareWAFRuleGroups(ctx)
	if err != nil {
		return CompiledSiteSnapshot{}, err
	}
	ruleGroups := make([]CompiledRuleGroup, 0, len(groups))
	graphs := make([]RuntimeRuleGraph, 0, len(groups))
	referencedIPGroupIDs := make(map[uint]struct{})
	enabledRuleIDs := make(map[uint]struct{})
	for _, group := range groups {
		if !group.Enabled {
			continue
		}
		var editorGraph RuleGraph
		if err = json.Unmarshal([]byte(group.Graph), &editorGraph); err != nil {
			return CompiledSiteSnapshot{}, fmt.Errorf("invalid graph data for WAF rule %s: %w", group.Name, err)
		}
		if err = ValidateRuleGraph(ctx, editorGraph, snapshotWAFIPGroupExists); err != nil {
			return CompiledSiteSnapshot{}, fmt.Errorf("invalid graph for WAF rule %s: %w", group.Name, err)
		}
		runtimeGraph, compileErr := CompileRuleGraph(editorGraph)
		if compileErr != nil {
			return CompiledSiteSnapshot{}, fmt.Errorf("failed to compile WAF rule %s: %w", group.Name, compileErr)
		}
		graphs = append(graphs, runtimeGraph)
		ruleGroups = append(ruleGroups, CompiledRuleGroup{
			ID: group.ID, Name: group.Name, Enabled: group.Enabled, IsGlobal: group.IsGlobal, Graph: runtimeGraph,
		})
		enabledRuleIDs[group.ID] = struct{}{}
		for _, id := range ReferencedIPGroupIDs(editorGraph) {
			referencedIPGroupIDs[id] = struct{}{}
		}
	}
	if err = ResolveAttackGroups(ctx, graphs...); err != nil {
		return CompiledSiteSnapshot{}, err
	}
	ipGroups, err := buildSnapshotWAFIPGroups(ctx, referencedIPGroupIDs)
	if err != nil {
		return CompiledSiteSnapshot{}, err
	}
	enabledRouteSiteNames := make(map[uint]string, len(routes))
	for _, route := range routes {
		enabledRouteSiteNames[route.RouteID] = route.SiteName
	}
	rawBindings, err := repository.ListOpenFlareWAFRuleGroupBindings(ctx)
	if err != nil {
		return CompiledSiteSnapshot{}, err
	}
	groupIDsByRoute := make(map[uint][]uint, len(rawBindings))
	for _, binding := range rawBindings {
		if _, ok := enabledRouteSiteNames[binding.ProxyRouteID]; !ok {
			continue
		}
		if _, enabled := enabledRuleIDs[binding.RuleGroupID]; enabled {
			groupIDsByRoute[binding.ProxyRouteID] = append(groupIDsByRoute[binding.ProxyRouteID], binding.RuleGroupID)
		}
	}
	bindings := make([]edgeconfig.WAFBinding, 0, len(enabledRouteSiteNames))
	for routeID, siteName := range enabledRouteSiteNames {
		bindings = append(bindings, edgeconfig.WAFBinding{
			RouteID:      routeID,
			SiteName:     siteName,
			RuleGroupIDs: nonNilUintSlice(groupIDsByRoute[routeID]),
		})
	}
	sort.Slice(bindings, func(i, j int) bool {
		if bindings[i].SiteName == bindings[j].SiteName {
			return bindings[i].RouteID < bindings[j].RouteID
		}
		return bindings[i].SiteName < bindings[j].SiteName
	})
	whitelist, err := SnapshotWAFWhitelist(ctx)
	if err != nil {
		return CompiledSiteSnapshot{}, err
	}
	return CompiledSiteSnapshot{RuleGroups: ruleGroups, IPGroups: ipGroups, Bindings: bindings, RequestWhitelist: whitelist}, nil
}

func nonNilUintSlice(values []uint) []uint {
	if values == nil {
		return make([]uint, 0)
	}
	return values
}

func validateSnapshotWAFIPGroupSize(groups []edgeconfig.WAFIPGroup) error {
	runtimeGroups := make(map[string]protocol.WAFIPGroup, len(groups))
	for _, group := range groups {
		ipList := group.IPList
		if !group.Enabled {
			ipList = []string{}
		}
		runtimeGroups[strconv.FormatUint(uint64(group.ID), 10)] = protocol.WAFIPGroup{
			ID:       group.ID,
			Name:     group.Name,
			Type:     group.Type,
			Enabled:  group.Enabled,
			IPList:   ipList,
			Checksum: strings.Repeat("0", wafIPGroupChecksumHexLength),
		}
	}
	return protocol.ValidateWAFIPGroupSnapshotSize(runtimeGroups)
}

func buildSnapshotWAFIPGroups(ctx context.Context, idSet map[uint]struct{}) ([]edgeconfig.WAFIPGroup, error) {
	if len(idSet) == 0 {
		return []edgeconfig.WAFIPGroup{}, nil
	}
	ids := make([]uint, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	groups, err := repository.ListOpenFlareWAFIPGroupsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	groupByID := make(map[uint]*model.OpenFlareWAFIPGroup, len(groups))
	for _, group := range groups {
		groupByID[group.ID] = group
	}
	snapshots := make([]edgeconfig.WAFIPGroup, 0, len(ids))
	for _, id := range ids {
		group := groupByID[id]
		if group == nil {
			return nil, fmt.Errorf("IP group %d was not found", id)
		}
		ipList, decodeErr := decodeIPList(group.IPList)
		if decodeErr != nil {
			return nil, decodeErr
		}
		snapshots = append(snapshots, edgeconfig.WAFIPGroup{
			ID:      group.ID,
			Name:    group.Name,
			Type:    group.Type,
			Enabled: group.Enabled,
			IPList:  ipList,
		})
	}
	if err = validateSnapshotWAFIPGroupSize(snapshots); err != nil {
		return nil, err
	}
	return snapshots, nil
}

func snapshotWAFIPGroupExists(ctx context.Context, id uint) (bool, error) {
	group, err := repository.GetOpenFlareWAFIPGroupByID(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return group != nil, err
}

func decodeIPList(raw string) ([]string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return []string{}, nil
	}
	var items []string
	if err := json.Unmarshal([]byte(text), &items); err != nil {
		return nil, errors.New("ip_list payload is invalid")
	}
	return items, nil
}
