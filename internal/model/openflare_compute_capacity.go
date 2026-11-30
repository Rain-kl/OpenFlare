// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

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
	computeBenchmarkProfile   = "coremark-v1.01-wasi-sdk34-wasmtime48.0.10-cranelift-fuel-v1"
	computeBenchmarkDigest    = "6bd5c7841a17844a35a95b17726c49999bd200b53e94a72b9054840fbfc4caf0"
	computeBenchmarkMaxAge    = 7 * 24 * time.Hour
	computeBenchmarkMinRun    = 10
	computeBenchmarkMaxRun    = 121
	computeBenchmarkMaxScore  = 1e9
)

// ComputeCapacity is a point-in-time sample of the managed executor's limits and headroom.
type ComputeCapacity struct {
	DirectIngress        bool              `json:"direct_ingress,omitempty"`
	Architecture         string            `json:"architecture"`
	Runtime              string            `json:"runtime"`
	AffinityCores        uint32            `json:"affinity_cores"`
	EffectiveCPUMillis   uint64            `json:"effective_cpu_millis"`
	MemoryLimitBytes     uint64            `json:"memory_limit_bytes"`
	MemoryAvailableBytes uint64            `json:"memory_available_bytes"`
	TemporaryFreeBytes   uint64            `json:"temporary_free_bytes"`
	TemporaryFreeInodes  uint64            `json:"temporary_free_inodes"`
	InvocationSlots      uint16            `json:"invocation_slots"`
	FreeInvocationSlots  uint16            `json:"free_invocation_slots"`
	DeploymentSlots      uint16            `json:"deployment_slots"`
	FreeDeploymentSlots  uint16            `json:"free_deployment_slots"`
	Benchmark            *ComputeBenchmark `json:"benchmark,omitempty"`
}

// ComputeBenchmark measures the pinned single-threaded Wasm workload under sampled CPU limits.
type ComputeBenchmark struct {
	Profile             string  `json:"profile"`
	ComponentSHA256     string  `json:"component_sha256"`
	Architecture        string  `json:"architecture"`
	AffinityCores       uint32  `json:"affinity_cores"`
	EffectiveCPUMillis  uint64  `json:"effective_cpu_millis"`
	IterationsPerSecond float64 `json:"iterations_per_second"`
	PerformanceSeconds  float64 `json:"performance_seconds"`
	ValidationSeconds   float64 `json:"validation_seconds"`
	CompileMillis       uint64  `json:"compile_ms"`
	MeasuredAtUnix      int64   `json:"measured_at_unix"`
}

// ComputePlacement constrains the executors selected when preparing a deployment.
type ComputePlacement struct {
	NodeType                string  `json:"node_type" binding:"required,oneof=edge_node compute_node"`
	NetworkGroup            string  `json:"network_group,omitempty" binding:"max=64"`
	MinAffinityCores        uint32  `json:"min_affinity_cores,omitempty"`
	MinEffectiveCPUMillis   uint64  `json:"min_effective_cpu_millis,omitempty"`
	MinMemoryAvailableBytes uint64  `json:"min_memory_available_bytes,omitempty"`
	MinTemporaryFreeBytes   uint64  `json:"min_temporary_free_bytes,omitempty"`
	MinTemporaryFreeInodes  uint64  `json:"min_temporary_free_inodes,omitempty"`
	MinCoreMarkScore        float64 `json:"min_coremark_score,omitempty" binding:"gte=0,lte=1000000000"`
	Replicas                uint8   `json:"replicas,omitempty" binding:"omitempty,min=1,max=4"`
	MinReady                uint8   `json:"min_ready,omitempty" binding:"omitempty,min=1,max=4"`
	ExecutorNodeIDs         []uint  `json:"executor_node_ids,omitempty" binding:"max=4,unique,dive,gt=0"`
}

// ReplicaCount defaults legacy placements to a single executor.
func (placement *ComputePlacement) ReplicaCount() int {
	if placement == nil {
		return 1
	}
	if len(placement.ExecutorNodeIDs) > 0 {
		return len(placement.ExecutorNodeIDs)
	}
	return max(1, int(placement.Replicas))
}

// RequiredReady returns the activation threshold, defaulting to all selected replicas.
func (placement *ComputePlacement) RequiredReady() int {
	if placement != nil && placement.MinReady != 0 {
		return int(placement.MinReady)
	}
	return placement.ReplicaCount()
}

// Matches checks placement conditions against a current sample for the package runtime.
func (placement ComputePlacement) Matches(sample *ComputeCapacity, runtime string) bool {
	if sample == nil || sample.Runtime != runtime || sample.FreeDeploymentSlots == 0 ||
		sample.AffinityCores < placement.MinAffinityCores || sample.EffectiveCPUMillis < placement.MinEffectiveCPUMillis ||
		sample.MemoryAvailableBytes < placement.MinMemoryAvailableBytes || sample.TemporaryFreeBytes < placement.MinTemporaryFreeBytes ||
		sample.TemporaryFreeInodes < placement.MinTemporaryFreeInodes {
		return false
	}
	return placement.MinCoreMarkScore == 0 || (sample.Benchmark != nil && sample.Benchmark.IterationsPerSecond >= placement.MinCoreMarkScore)
}

// CurrentBenchmark checks the pinned profile, CPU limits and age at the time of use.
func (sample ComputeCapacity) CurrentBenchmark(now time.Time) *ComputeBenchmark {
	benchmark := sample.Benchmark
	if benchmark == nil || benchmark.Profile != computeBenchmarkProfile || benchmark.ComponentSHA256 != computeBenchmarkDigest ||
		benchmark.Architecture != sample.Architecture || benchmark.AffinityCores != sample.AffinityCores ||
		benchmark.EffectiveCPUMillis != sample.EffectiveCPUMillis || !benchmark.validTimings() {
		return nil
	}
	if age := now.Sub(time.Unix(benchmark.MeasuredAtUnix, 0)); age < -time.Minute || age >= computeBenchmarkMaxAge {
		return nil
	}
	return benchmark
}

func (benchmark ComputeBenchmark) validTimings() bool {
	return benchmark.IterationsPerSecond > 0 && benchmark.IterationsPerSecond <= computeBenchmarkMaxScore &&
		validBenchmarkDuration(benchmark.PerformanceSeconds) && validBenchmarkDuration(benchmark.ValidationSeconds)
}

func validBenchmarkDuration(seconds float64) bool {
	return seconds >= computeBenchmarkMinRun && seconds <= computeBenchmarkMaxRun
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
	sample.Benchmark = sample.CurrentBenchmark(now)
	return &sample
}
