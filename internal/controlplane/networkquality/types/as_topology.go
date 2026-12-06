// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package types defines network quality inputs and projections.
package types

import (
	"time"
)

// ObservedASEdge describes a newly observed AS-to-AS hop measurement to merge into of_as_topology_edges.
type ObservedASEdge struct {
	SrcASN   uint32
	DstASN   uint32
	EdgeType string
	HopRTTMs float64
	SeenAt   time.Time
}
