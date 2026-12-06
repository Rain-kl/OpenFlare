// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package model

import "time"

const (
	// DNSInstanceModeEmbedded identifies the controller-managed local SmartDNS runner.
	DNSInstanceModeEmbedded = "embedded"
	// DNSInstanceModeStandalone identifies an externally deployed openflare-dns instance.
	DNSInstanceModeStandalone = "standalone"

	// DNSInstanceStatusPending indicates a newly created instance awaiting registration/heartbeat.
	DNSInstanceStatusPending = "pending"
	// DNSInstanceStatusOnline indicates an active instance inside the heartbeat window.
	DNSInstanceStatusOnline = "online"
	// DNSInstanceStatusOffline indicates an instance whose heartbeat timed out.
	DNSInstanceStatusOffline = "offline"
	// DNSInstanceStatusQuarantined indicates an isolated instance blocked from snapshot/WS access.
	DNSInstanceStatusQuarantined = "quarantined"

	// DNSPolicyScopeAll applies a resolution policy to every SmartDNS-managed domain.
	DNSPolicyScopeAll = "all"
	// DNSPolicyScopeDomains restricts a policy to an explicit domain / wildcard list.
	DNSPolicyScopeDomains = "domains"

	// DNSPolicyStrategySmart selects the best edge node via latency, load, geo, and tag weights.
	DNSPolicyStrategySmart = "smart"
	// DNSPolicyStrategyLoadBalance distributes traffic across nodes weighted by capacity and tags.
	DNSPolicyStrategyLoadBalance = "load_balance"
	// DNSPolicyStrategyCustom executes a compiled GoRules JDM decision graph.
	DNSPolicyStrategyCustom = "custom"

	// DNSPolicyFallbackSmart falls back to global smart selection across healthy nodes.
	DNSPolicyFallbackSmart = "smart"
	// DNSPolicyFallbackLoadBalance falls back to capacity-weighted load balancing across healthy nodes.
	DNSPolicyFallbackLoadBalance = "load_balance"
	// DNSPolicyFallbackStaticNodes falls back to an operator-specified static node list.
	DNSPolicyFallbackStaticNodes = "static_nodes"
	// DNSPolicyFallbackAllHealthy falls back to all non-quarantined online edge nodes.
	DNSPolicyFallbackAllHealthy = "all_healthy"
)

// SmartDNS remote update statuses.
const (
	DNSUpdateQueued    = "queued"
	DNSUpdateRunning   = "running"
	DNSUpdateSucceeded = "succeeded"
	DNSUpdateFailed    = "failed"
	DNSUpdateTimedOut  = "timed_out"
)

// OpenFlareDNSMetricSnapshot mirrors of_dns_metric_snapshots for controller APIs and logstore insertion.
type OpenFlareDNSMetricSnapshot struct {
	ID                 uint64    `json:"id,string" gorm:"column:id;primaryKey"`
	InstanceID         string    `json:"instance_id" gorm:"column:instance_id;size:64;not null"`
	CapturedAt         time.Time `json:"captured_at" gorm:"column:captured_at"`
	QueriesTotal       uint64    `json:"queries_total" gorm:"column:queries_total"`
	QueriesSuccess     uint64    `json:"queries_success" gorm:"column:queries_success"`
	QueriesNXDomain    uint64    `json:"queries_nxdomain" gorm:"column:queries_nxdomain"`
	QueriesServFail    uint64    `json:"queries_servfail" gorm:"column:queries_servfail"`
	QueriesRateLimited uint64    `json:"queries_ratelimited" gorm:"column:queries_ratelimited"`
	QPS                float64   `json:"qps" gorm:"column:qps"`
	LatencyP50Ms       float64   `json:"latency_p50_ms" gorm:"column:latency_p50_ms"`
	LatencyP95Ms       float64   `json:"latency_p95_ms" gorm:"column:latency_p95_ms"`
	LatencyP99Ms       float64   `json:"latency_p99_ms" gorm:"column:latency_p99_ms"`
	CacheHitRatio      float64   `json:"cache_hit_ratio" gorm:"column:cache_hit_ratio"`
	SnapshotVersion    uint64    `json:"snapshot_version" gorm:"column:snapshot_version"`
	CPUUsagePercent    float64   `json:"cpu" gorm:"column:cpu"`
	MemoryUsagePercent float64   `json:"ram_percent" gorm:"column:ram_percent"`
	CreatedAt          time.Time `json:"created_at" gorm:"column:created_at"`
}

// TableName returns the GORM table name.
func (OpenFlareDNSMetricSnapshot) TableName() string {
	return "of_dns_metric_snapshots"
}
