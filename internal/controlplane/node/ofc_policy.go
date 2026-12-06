// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

// OFCPolicy defines the controller's OFC topology adaptation settings.
type OFCPolicy struct {
	AdaptiveTopology bool `json:"adaptive_topology,omitempty"`
}
