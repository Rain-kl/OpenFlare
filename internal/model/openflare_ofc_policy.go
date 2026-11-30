// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"slices"
)

// OFCPolicy defines the controller's OFC routing and cold-fill permissions.
type OFCPolicy struct {
	TwoHopGroup      string         `json:"two_hop_group,omitempty" mapstructure:"ofc_two_hop_group"`
	ThreeHopGroup    string         `json:"three_hop_group,omitempty" mapstructure:"ofc_three_hop_group"`
	ProbeGroup       string         `json:"probe_group,omitempty" mapstructure:"ofc_probe_group"`
	AdaptiveTopology bool           `json:"adaptive_topology,omitempty" mapstructure:"ofc_adaptive_topology"`
	FillGroups       []OFCFillGroup `json:"fill_groups,omitempty" mapstructure:"ofc_fill_groups"`
	BackboneLinks    []OFCLink      `json:"backbone_links,omitempty" mapstructure:"ofc_backbone_links"`
}

// OFCFillGroup lists eligible owner candidates in one Edge network group.
type OFCFillGroup struct {
	NetworkGroup string   `json:"network_group" mapstructure:"network_group"`
	Owners       []string `json:"owners" mapstructure:"owners"`
}

// OFCLink explicitly authorizes one pair of public Edge endpoints.
type OFCLink struct {
	Left  OFCEndpoint `json:"left" mapstructure:"left"`
	Right OFCEndpoint `json:"right" mapstructure:"right"`
}

// OFCEndpoint pins an Edge identity to its authorized network group.
type OFCEndpoint struct {
	NodeID       string `json:"node_id" mapstructure:"node_id"`
	NetworkGroup string `json:"network_group" mapstructure:"network_group"`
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
	return nil
}
