// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

type activeConfigSnapshot struct {
	WAF edgeconfig.WAFDocument `json:"waf"`
}

type runtimeIPMatchConfig struct {
	IPs        []string `json:"ips,omitempty"`
	CIDRs      []string `json:"cidrs,omitempty"`
	IPGroupIDs []uint   `json:"ip_group_ids,omitempty"`
}

// WAFIPGroupsForAgent builds agent-facing WAF IP group payloads for the given ids.
func WAFIPGroupsForAgent(ctx context.Context, ids []uint) ([]protocol.WAFIPGroup, error) {
	return validatedAgentWAFIPGroups(ctx, ids, false, enginePingora)
}

// ChangedWAFIPGroupsForAgent returns WAF IP groups whose checksums differ from the agent state.
func ChangedWAFIPGroupsForAgent(ctx context.Context, ids []uint, checksums map[string]string) ([]protocol.WAFIPGroup, error) {
	return changedWAFIPGroups(ctx, ids, checksums, enginePingora)
}

func changedWAFIPGroups(ctx context.Context, ids []uint, checksums map[string]string, engine string) ([]protocol.WAFIPGroup, error) {
	groups, err := validatedAgentWAFIPGroups(ctx, ids, true, engine)
	if err != nil {
		return nil, err
	}
	changed := make([]protocol.WAFIPGroup, 0, len(groups))
	for _, group := range groups {
		if strings.TrimSpace(checksums[strconv.FormatUint(uint64(group.ID), 10)]) == group.Checksum {
			continue
		}
		changed = append(changed, group)
	}
	return changed, nil
}

func validatedAgentWAFIPGroups(ctx context.Context, ids []uint, fallbackToActive bool, engine string) ([]protocol.WAFIPGroup, error) {
	targetIDs := uniqueUintIDs(ids)
	activeIDs, err := activeConfigWAFIPGroupIDs(ctx, engine)
	if err != nil {
		return nil, err
	}
	if len(targetIDs) == 0 && fallbackToActive {
		targetIDs = activeIDs
	}
	if len(targetIDs) == 0 {
		return []protocol.WAFIPGroup{}, nil
	}

	validationIDs := uniqueUintIDs(append(append([]uint{}, activeIDs...), targetIDs...))
	allGroups, err := buildAgentWAFIPGroups(ctx, validationIDs)
	if err != nil {
		return nil, err
	}
	runtimeGroups := make(map[string]protocol.WAFIPGroup, len(allGroups))
	for _, group := range allGroups {
		runtimeGroups[strconv.FormatUint(uint64(group.ID), 10)] = group
	}
	if err = protocol.ValidateWAFIPGroupSnapshotSize(runtimeGroups); err != nil {
		return nil, err
	}

	targetSet := make(map[uint]struct{}, len(targetIDs))
	for _, id := range targetIDs {
		targetSet[id] = struct{}{}
	}
	result := make([]protocol.WAFIPGroup, 0, len(targetIDs))
	for _, group := range allGroups {
		if _, ok := targetSet[group.ID]; ok {
			result = append(result, group)
		}
	}
	return result, nil
}

func buildAgentWAFIPGroups(ctx context.Context, ids []uint) ([]protocol.WAFIPGroup, error) {
	ids = uniqueUintIDs(ids)
	if len(ids) == 0 {
		return []protocol.WAFIPGroup{}, nil
	}
	slices.Sort(ids)
	groups, err := cpsecurity.ListWAFIPGroupsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	groupByID := make(map[uint]*model.OpenFlareWAFIPGroup, len(groups))
	for _, group := range groups {
		groupByID[group.ID] = group
	}
	result := make([]protocol.WAFIPGroup, 0, len(ids))
	for _, id := range ids {
		group := groupByID[id]
		if group == nil {
			continue
		}
		agentGroup, err := buildAgentWAFIPGroup(group)
		if err != nil {
			return nil, err
		}
		result = append(result, agentGroup)
	}
	return result, nil
}

func buildAgentWAFIPGroup(group *model.OpenFlareWAFIPGroup) (protocol.WAFIPGroup, error) {
	if group == nil {
		return protocol.WAFIPGroup{}, errors.New("IP group was not found")
	}
	ips, err := decodeWAFIPGroupStringList(group.IPList)
	if err != nil {
		return protocol.WAFIPGroup{}, err
	}
	if !group.Enabled {
		ips = []string{}
	}
	agentGroup := protocol.WAFIPGroup{
		ID:      group.ID,
		Name:    group.Name,
		Type:    group.Type,
		Enabled: group.Enabled,
		IPList:  ips,
	}
	agentGroup.Checksum = checksumAgentWAFIPGroup(agentGroup)
	return agentGroup, nil
}

func checksumAgentWAFIPGroup(group protocol.WAFIPGroup) string {
	payload := struct {
		ID      uint     `json:"id"`
		Enabled bool     `json:"enabled"`
		IPList  []string `json:"ip_list"`
	}{
		ID:      group.ID,
		Enabled: group.Enabled,
		IPList:  append([]string{}, group.IPList...),
	}
	sort.Strings(payload.IPList)
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func activeConfigWAFIPGroupIDs(ctx context.Context, engine string) ([]uint, error) {
	version, err := publication.ActiveSiteRelease(ctx, engine)
	if err != nil {
		if isActiveConfigNotFound(err) {
			return []uint{}, nil
		}
		return nil, err
	}
	source, err := publication.SiteReleaseSource(ctx, version)
	if err != nil {
		return nil, err
	}
	snapshot, err := parseActiveConfigSnapshot(source.SnapshotJSON)
	if err != nil {
		return nil, err
	}
	idSet := make(map[uint]struct{})
	for _, group := range snapshot.WAF.RuleGroups {
		// Retain legacy flattened references while older active snapshots may
		// still exist during a rolling Server upgrade.
		for _, id := range group.IPWhitelistGroups {
			if id > 0 {
				idSet[id] = struct{}{}
			}
		}
		for _, id := range group.IPBlacklistGroups {
			if id > 0 {
				idSet[id] = struct{}{}
			}
		}
		for nodeID, node := range group.Graph.Nodes {
			if node.Type != "ip_match" {
				continue
			}
			ids, err := runtimeIPMatchGroupIDs(node.Config)
			if err != nil {
				return nil, fmt.Errorf("invalid IP match configuration in active WAF rule %d, node %s: %w", group.ID, nodeID, err)
			}
			for _, id := range ids {
				if id > 0 {
					idSet[id] = struct{}{}
				}
			}
		}
	}
	ids := make([]uint, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

func runtimeIPMatchGroupIDs(raw json.RawMessage) ([]uint, error) {
	var config runtimeIPMatchConfig
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, err
	}
	return config.IPGroupIDs, nil
}

func parseActiveConfigSnapshot(snapshotJSON string) (*activeConfigSnapshot, error) {
	text := strings.TrimSpace(snapshotJSON)
	if text == "" {
		return &activeConfigSnapshot{}, nil
	}
	var snapshot activeConfigSnapshot
	if err := json.Unmarshal([]byte(text), &snapshot); err != nil {
		return nil, err
	}
	if snapshot.WAF.RuleGroups == nil {
		snapshot.WAF.RuleGroups = []edgeconfig.WAFRuleGroup{}
	}
	return &snapshot, nil
}

func decodeWAFIPGroupStringList(raw string) ([]string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return []string{}, nil
	}
	var items []string
	if err := json.Unmarshal([]byte(text), &items); err != nil {
		return nil, err
	}
	return items, nil
}

func uniqueUintIDs(ids []uint) []uint {
	normalized := make([]uint, 0, len(ids))
	seen := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		normalized = append(normalized, id)
	}
	return normalized
}
