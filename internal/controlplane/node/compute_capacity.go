// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package node

import (
	"encoding/json"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// CurrentComputeCapacity returns the latest usable sample for an eligible executor.
func CurrentComputeCapacity(node *model.OpenFlareNode, now time.Time) *protocol.ComputeCapacity {
	if node.ComputeCapacityAt == nil || node.IsQuarantined() || node.Engine != "pingora" ||
		(node.NodeType != "edge_node" && node.NodeType != model.OpenFlareComputeNodeType) {
		return nil
	}
	if age := now.Sub(*node.ComputeCapacityAt); age < 0 || age >= protocol.ComputeCapacityMaxAge {
		return nil
	}
	var sample protocol.ComputeCapacity
	if json.Unmarshal([]byte(node.ComputeCapacityJSON), &sample) != nil || !sample.Valid() {
		return nil
	}
	sample.Benchmark = sample.CurrentBenchmark(now)
	return &sample
}
