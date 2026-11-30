// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"
	"slices"

	"github.com/Rain-kl/Wavelet/internal/model"
)

const ofcHTTPKey = "ofc-http.v1"

type ofcHTTPDirectory struct {
	Group      string   `json:"group"`
	Routes     []uint64 `json:"routes"`
	Generation uint64   `json:"generation"`
}

func describeOFCHTTP(ctx context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	if node.OFCPeerPort == 0 || !ofcEligible(node) {
		return nil, nil
	}
	for _, entry := range ofcPolicy(ctx).HTTPGroups {
		if entry.NetworkGroup != node.NetworkGroup || len(entry.RouteIDs) == 0 {
			continue
		}
		routes := slices.Clone(entry.RouteIDs)
		slices.Sort(routes)
		resource, err := inlineResource(ofcHTTPDirectory{
			Group: node.NetworkGroup, Routes: slices.Compact(routes), Generation: entry.Generation,
		}, "")
		return map[string]configResource{ofcHTTPKey: resource}, err
	}
	return nil, nil
}
