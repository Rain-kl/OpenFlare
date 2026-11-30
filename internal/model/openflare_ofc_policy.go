// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"slices"
)

// OFCPolicy defines the controller's OFC routing and cache sharing permissions.
type OFCPolicy struct {
	TwoHopGroup      string         `json:"two_hop_group,omitempty"`
	ThreeHopGroup    string         `json:"three_hop_group,omitempty"`
	ProbeGroup       string         `json:"probe_group,omitempty"`
	AdaptiveTopology bool           `json:"adaptive_topology,omitempty"`
	FillGroups       []OFCFillGroup `json:"fill_groups,omitempty"`
	BackboneLinks    []OFCLink      `json:"backbone_links,omitempty"`
	HTTPGroups       []OFCHTTPGroup `json:"http_groups,omitempty"`
}

// OFCHTTPGroup grants a network group permission to share public site responses.
type OFCHTTPGroup struct {
	NetworkGroup string   `json:"network_group"`
	RouteIDs     []uint64 `json:"route_ids"`
	Generation   uint64   `json:"generation"`
}

// OFCFillGroup lists eligible owner candidates in one Edge network group.
type OFCFillGroup struct {
	NetworkGroup string   `json:"network_group"`
	Owners       []string `json:"owners"`
}

// OFCLink explicitly authorizes one pair of public Edge endpoints.
type OFCLink struct {
	Left  OFCEndpoint `json:"left"`
	Right OFCEndpoint `json:"right"`
}

// OFCEndpoint pins an Edge identity to its authorized network group.
type OFCEndpoint struct {
	NodeID       string `json:"node_id"`
	NetworkGroup string `json:"network_group"`
}

// FillOwners returns the configured owner candidates for a network group.
func (policy OFCPolicy) FillOwners(group string) []string {
	if index := slices.IndexFunc(policy.FillGroups, func(entry OFCFillGroup) bool { return entry.NetworkGroup == group }); index >= 0 {
		return policy.FillGroups[index].Owners
	}
	return nil
}

// Validate checks the connection and directory limits before saving a policy.
func (policy OFCPolicy) Validate() error {
	const maxBackbones, maxBackbonesPerGroup, maxFillOwners = 128, 2, 16
	if len(policy.BackboneLinks) > maxBackbones {
		return errors.New("too many OFC backbone pairs")
	}
	byNode, byGroup := make(map[string]bool), make(map[string]int)
	for _, link := range policy.BackboneLinks {
		if link.Left.NetworkGroup == link.Right.NetworkGroup {
			return errors.New("OFC backbone pair must span different network groups")
		}
		for _, end := range []OFCEndpoint{link.Left, link.Right} {
			if end.NodeID == "" || len(end.NodeID) > 64 || end.NetworkGroup == "" || byNode[end.NodeID] {
				return errors.New("invalid or duplicate OFC backbone endpoint")
			}
			byNode[end.NodeID] = true
			byGroup[end.NetworkGroup]++
			if byGroup[end.NetworkGroup] > maxBackbonesPerGroup {
				return errors.New("too many OFC backbone endpoints in one group")
			}
		}
	}
	for _, group := range policy.FillGroups {
		if len(group.Owners) > maxFillOwners {
			return errors.New("too many OFC fill owners")
		}
	}
	httpGroups := make(map[string]bool, len(policy.HTTPGroups))
	for _, group := range policy.HTTPGroups {
		if group.NetworkGroup == "" || httpGroups[group.NetworkGroup] ||
			group.Generation == 0 || len(group.RouteIDs) > 128 || slices.Contains(group.RouteIDs, 0) {
			return errors.New("invalid or duplicate OFC HTTP network group")
		}
		httpGroups[group.NetworkGroup] = true
	}
	return nil
}
