// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// The Edge compares revisions against its applied groups. Validate the full
// active set before advertising any individual resource, even on a single pull.
func activeWAFIPGroups(ctx context.Context) (map[string]protocol.WAFIPGroup, error) {
	ids, err := publication.ActiveWAFIPGroupIDs(ctx)
	if isActiveConfigNotFound(err) {
		return nil, nil
	}
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	groups, err := cpsecurity.ListWAFIPGroupsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	groupByID := make(map[uint]*cpsecurity.WAFIPGroup, len(groups))
	for _, group := range groups {
		groupByID[group.ID] = group
	}
	runtimeGroups := make(map[string]protocol.WAFIPGroup, len(groups))
	for _, id := range ids {
		group := groupByID[id]
		if group == nil {
			continue
		}
		agentGroup, err := buildAgentWAFIPGroup(group)
		if err != nil {
			return nil, err
		}
		runtimeGroups[strconv.FormatUint(uint64(id), 10)] = agentGroup
	}
	if err := protocol.ValidateWAFIPGroupSnapshotSize(runtimeGroups); err != nil {
		return nil, err
	}
	return runtimeGroups, nil
}

func buildAgentWAFIPGroup(group *cpsecurity.WAFIPGroup) (protocol.WAFIPGroup, error) {
	ips, err := cpsecurity.DecodeWAFIPList(group.IPList)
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
