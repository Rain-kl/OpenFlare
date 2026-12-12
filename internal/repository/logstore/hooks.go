// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"sync"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// AccessLogHooks 节点访问日志异步入队回调（由 logwriter 装配）。
type AccessLogHooks struct {
	CommittedRequests     *RequestSignals
	QueueNodeAccessLogs   func(logs []analyticsmodel.NodeAccessLog)
	PendingAccessDelivery func(AccessDelivery) (bool, error)
	QueueAccessDelivery   func(context.Context, AccessDelivery, []analyticsmodel.NodeAccessLog) error
	QueueAccessReadback   func(context.Context, AccessDelivery, []analyticsmodel.NodeAccessLog) error
}

// ObservabilityHooks 可观测异步入队回调（由 logwriter 装配）。
type ObservabilityHooks struct {
	QueueComputeMetricSnapshot func(record analyticsmodel.ComputeMetricSnapshot)
	QueueMetricSnapshot        func(record analyticsmodel.NodeMetricSnapshot)
	QueuePingRecord            func(record analyticsmodel.NodePingRecord)
	QueueNetworkQualitySample  func(record analyticsmodel.NetworkQualitySample)
	QueueDNSMetricSnapshot     func(record analyticsmodel.DNSMetricSnapshot)
}

var (
	hooksMu            sync.RWMutex
	accessLogHooks     AccessLogHooks
	observabilityHooks ObservabilityHooks
)

// SetAccessLogHooks 注册节点访问日志异步入队回调。
func SetAccessLogHooks(h AccessLogHooks) {
	hooksMu.Lock()
	accessLogHooks = h
	hooksMu.Unlock()
}

// SetObservabilityHooks 注册可观测异步入队回调。
func SetObservabilityHooks(h ObservabilityHooks) {
	hooksMu.Lock()
	observabilityHooks = h
	hooksMu.Unlock()
}

// currentAccessLogHooks 返回当前 hooks 快照（未注册时为 zero value，调用方判空跳过）。
func currentAccessLogHooks() AccessLogHooks {
	hooksMu.RLock()
	defer hooksMu.RUnlock()
	return accessLogHooks
}

// currentObservabilityHooks 返回当前 hooks 快照（未注册时为 zero value，调用方判空跳过）。
func currentObservabilityHooks() ObservabilityHooks {
	hooksMu.RLock()
	defer hooksMu.RUnlock()
	return observabilityHooks
}
