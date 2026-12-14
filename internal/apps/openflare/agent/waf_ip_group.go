// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"sync/atomic"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// Keep only the last successful encoding. Every request re-reads the primary
// inputs, including member order, so a concurrent replacement can only cause a miss.
type ipGroupEncoding struct {
	inputs    []cpsecurity.RuntimeIPGroup
	resources map[string]configResource
}

var lastIPGroupEncoding atomic.Pointer[ipGroupEncoding]

func activeIPGroupInputs(ctx context.Context) ([]cpsecurity.RuntimeIPGroup, error) {
	meta, err := configSiteMetadata(ctx)
	if isActiveConfigNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ids, err := publication.PublishedWAFIPGroupIDs(ctx, meta)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	return cpsecurity.ListRuntimeIPGroups(ctx, ids)
}

func describeIPGroups(ctx context.Context, _ *cpnode.OpenFlareNode) (map[string]configResource, error) {
	groups, err := activeIPGroupInputs(ctx)
	if err != nil {
		return nil, err
	}
	if prev := lastIPGroupEncoding.Load(); prev != nil && slices.Equal(prev.inputs, groups) {
		return prev.resources, nil
	}

	runtimeGroups, err := buildRuntimeIPGroups(groups)
	if err != nil {
		return nil, err
	}
	resources := make(map[string]configResource, len(groups))
	for id, group := range runtimeGroups {
		resource, err := inlineResource(group, group.Checksum)
		if err != nil {
			return nil, err
		}
		resources[ipGroupPrefix+id] = resource
	}
	if !retainIPGroupEncoding(groups) {
		return resources, nil
	}
	lastIPGroupEncoding.Store(&ipGroupEncoding{inputs: groups, resources: resources})
	return resources, nil
}

// retainIPGroupEncoding bounds the source payload pinned by the cache. The
// runtime document is already size-checked, but a disabled group keeps an
// arbitrarily large member list that only the input slice would retain.
func retainIPGroupEncoding(groups []cpsecurity.RuntimeIPGroup) bool {
	retained := 0
	for _, group := range groups {
		retained += len(group.IPList) + len(group.Name) + len(group.Type)
		if retained > protocol.MaxWAFIPGroupSnapshotBytes {
			return false
		}
	}
	return true
}

func buildRuntimeIPGroups(groups []cpsecurity.RuntimeIPGroup) (map[string]protocol.WAFIPGroup, error) {
	runtimeGroups := make(map[string]protocol.WAFIPGroup, len(groups))
	for _, group := range groups {
		agentGroup, err := buildAgentWAFIPGroup(group)
		if err != nil {
			return nil, err
		}
		runtimeGroups[strconv.FormatUint(uint64(group.ID), 10)] = agentGroup
	}
	// Even a single pull must validate the complete runtime document.
	if err := protocol.ValidateWAFIPGroupSnapshotSize(runtimeGroups); err != nil {
		return nil, err
	}
	return runtimeGroups, nil
}

func buildAgentWAFIPGroup(group cpsecurity.RuntimeIPGroup) (protocol.WAFIPGroup, error) {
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
	slices.Sort(payload.IPList)
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
