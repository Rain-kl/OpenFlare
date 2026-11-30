// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"time"
)

// ComputeCapacityMaxAge limits how long a heartbeat sample can be used for placement.
const ComputeCapacityMaxAge = 30 * time.Second

const (
	minComputeInvocationSlots = 1
	minComputeDeploymentSlots = 2
	maxComputeSlots           = 16
)

// ComputeCapacity is a point-in-time sample of the managed executor's limits and headroom.
type ComputeCapacity struct {
	Architecture         string `json:"architecture"`
	Runtime              string `json:"runtime"`
	AffinityCores        uint32 `json:"affinity_cores"`
	EffectiveCPUMillis   uint64 `json:"effective_cpu_millis"`
	MemoryLimitBytes     uint64 `json:"memory_limit_bytes"`
	MemoryAvailableBytes uint64 `json:"memory_available_bytes"`
	TemporaryFreeBytes   uint64 `json:"temporary_free_bytes"`
	TemporaryFreeInodes  uint64 `json:"temporary_free_inodes"`
	InvocationSlots      uint16 `json:"invocation_slots"`
	FreeInvocationSlots  uint16 `json:"free_invocation_slots"`
	DeploymentSlots      uint16 `json:"deployment_slots"`
	FreeDeploymentSlots  uint16 `json:"free_deployment_slots"`
}

// Valid checks that a sample uses supported architectures and consistent resource counters.
func (sample ComputeCapacity) Valid() bool {
	return (sample.Architecture == "aarch64" || sample.Architecture == "x86_64") &&
		sample.AffinityCores > 0 && sample.EffectiveCPUMillis > 0 &&
		sample.EffectiveCPUMillis <= uint64(sample.AffinityCores)*1000 &&
		sample.MemoryLimitBytes > 0 && sample.MemoryAvailableBytes <= sample.MemoryLimitBytes &&
		validComputeSlots(sample.InvocationSlots, sample.FreeInvocationSlots, minComputeInvocationSlots) &&
		validComputeSlots(sample.DeploymentSlots, sample.FreeDeploymentSlots, minComputeDeploymentSlots)
}

func validComputeSlots(capacity, free, minimum uint16) bool {
	return capacity >= minimum && capacity <= maxComputeSlots && free <= capacity
}

// CurrentComputeCapacity returns the latest usable sample for an eligible executor.
func (node *OpenFlareNode) CurrentComputeCapacity(now time.Time) *ComputeCapacity {
	if node.ComputeCapacityAt == nil || node.IsQuarantined() || node.Engine != "pingora" ||
		(node.NodeType != "edge_node" && node.NodeType != OpenFlareComputeNodeType) {
		return nil
	}
	if age := now.Sub(*node.ComputeCapacityAt); age < 0 || age >= ComputeCapacityMaxAge {
		return nil
	}
	var sample ComputeCapacity
	if json.Unmarshal([]byte(node.ComputeCapacityJSON), &sample) != nil || !sample.Valid() {
		return nil
	}
	return &sample
}
