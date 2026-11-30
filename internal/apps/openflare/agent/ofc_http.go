// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"errors"
	"slices"

	"github.com/Rain-kl/Wavelet/internal/infra/config"
	"github.com/Rain-kl/Wavelet/internal/model"
)

const ofcHTTPKey = "ofc-http.v1"
const maxOFCHTTPRoutes = 128

type ofcHTTPDirectory struct {
	Group      string   `json:"group"`
	Routes     []uint64 `json:"routes"`
	Generation uint64   `json:"generation"`
}

func describeOFCHTTP(_ context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	if node.OFCPeerPort == 0 || !ofcEligible(node) {
		return nil, nil
	}
	var entry *config.OFCHTTPGroupConfig
	for i := range config.Config.OFCHTTPGroups {
		candidate := &config.Config.OFCHTTPGroups[i]
		if candidate.NetworkGroup != node.NetworkGroup {
			continue
		}
		if entry != nil {
			return nil, errors.New("duplicate OFC HTTP network group")
		}
		entry = candidate
	}
	if entry == nil || len(entry.RouteIDs) == 0 {
		return nil, nil
	}
	if entry.Generation == 0 || len(entry.RouteIDs) > maxOFCHTTPRoutes || slices.Contains(entry.RouteIDs, 0) {
		return nil, errors.New("invalid OFC HTTP directory")
	}
	routes := slices.Clone(entry.RouteIDs)
	slices.Sort(routes)
	resource, err := inlineResource(ofcHTTPDirectory{
		Group: node.NetworkGroup, Routes: slices.Compact(routes), Generation: entry.Generation,
	}, "")
	return map[string]configResource{ofcHTTPKey: resource}, err
}
