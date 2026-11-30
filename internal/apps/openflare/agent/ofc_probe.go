// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/Wavelet/internal/infra/config"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/repository"
)

const (
	ofcProbeKey        = "ofc-probe.v1"
	ofcProbeCapability = "ofc-probe.v1"
	ofcProbeRadius     = 8
	ofcProbePeriod     = 2 * time.Minute
)

func describeOFCProbe(ctx context.Context, node *model.OpenFlareNode) (map[string]configResource, error) {
	if node.OFCPeerPort == 0 || !ofcEligible(node) || !node.HasCapability(ofcProbeCapability) ||
		config.Config.OFCProbeGroup != node.NetworkGroup {
		return nil, nil
	}
	now := time.Now()
	window, err := repository.ListOpenFlareOFCProbeWindow(ctx, node, now.Add(-ofcPeerLifetime), ofcProbeRadius)
	if err != nil {
		return nil, err
	}
	window = append(window, *node)
	slices.SortFunc(window, func(a, b model.OpenFlareNode) int { return strings.Compare(a.NodeID, b.NodeID) })
	index := slices.IndexFunc(window, func(member model.OpenFlareNode) bool { return member.NodeID == node.NodeID })
	round := strconv.FormatInt(now.Unix()/int64(ofcProbePeriod/time.Second), 10)
	candidate := selectOFCProbe(window, index, round)
	if candidate < 0 {
		return nil, nil
	}
	resource, err := inlineResource(ofcNeighbor(window[candidate]), round)
	return map[string]configResource{ofcProbeKey: resource}, err
}

// A shared ordering of undirected pairs lets both endpoints choose the same
// assignment from overlapping bounded windows without a leader or a group scan.
func selectOFCProbe(window []model.OpenFlareNode, index int, round string) int {
	candidate := preferredOFCProbe(window, index, round)
	if candidate >= 0 && preferredOFCProbe(window, candidate, round) == index {
		return candidate
	}
	return -1
}

func preferredOFCProbe(window []model.OpenFlareNode, index int, round string) int {
	best := -1
	var bestScore uint64
	for i := max(0, index-ofcProbeRadius); i < min(len(window), index+ofcProbeRadius+1); i++ {
		if i >= index-repository.OFCNeighborsPerSide && i <= index+repository.OFCNeighborsPerSide {
			continue
		}
		peer := &window[i]
		if !isPublicNodeIP(peer.IP) || !peer.HasCapability(ofcProbeCapability) {
			continue
		}
		digest := sha256.Sum256([]byte(round + "\x00" + window[min(index, i)].NodeID + "\x00" + window[max(index, i)].NodeID))
		score := binary.BigEndian.Uint64(digest[:])
		if best < 0 || score < bestScore {
			best, bestScore = i, score
		}
	}
	return best
}
