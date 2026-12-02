// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package model

// OFCPolicy defines the controller's OFC topology adaptation settings.
type OFCPolicy struct {
	AdaptiveTopology bool `json:"adaptive_topology,omitempty"`
}

// Validate checks the policy fields before saving.
func (policy OFCPolicy) Validate() error {
	return nil
}
