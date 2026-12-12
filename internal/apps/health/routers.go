// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package health 提供健康检查、就绪探测与基础运行指标端点。
package health

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	readinessCheckTimeout     = 2 * time.Second
	databaseUnavailableReason = "database unavailable"
)

// BatchWriterStatsProvider supplies queue depth and error counters for Prometheus metrics.
type BatchWriterStatsProvider func() []analytics.BatchWriterStats

var (
	processStartedAt = time.Now()

	httpRequestsInFlight atomic.Int64
	httpRequests2xx      atomic.Uint64
	httpRequests3xx      atomic.Uint64
	httpRequests4xx      atomic.Uint64
	httpRequests5xx      atomic.Uint64

	statsMu        sync.RWMutex
	statsProviders []BatchWriterStatsProvider
)

// RegisterBatchWriterStatsProvider registers an asynchronous batch writer stats source for /metrics.
func RegisterBatchWriterStatsProvider(provider BatchWriterStatsProvider) {
	if provider == nil {
		return
	}
	statsMu.Lock()
	defer statsMu.Unlock()
	statsProviders = append(statsProviders, provider)
}

func collectBatchWriterStats() []analytics.BatchWriterStats {
	statsMu.RLock()
	providers := append([]BatchWriterStatsProvider(nil), statsProviders...)
	statsMu.RUnlock()

	var all []analytics.BatchWriterStats
	for _, provider := range providers {
		all = append(all, provider()...)
	}
	return all
}

// TrackHTTP records lightweight in-flight and status-bucket HTTP request counters.
func TrackHTTP() gin.HandlerFunc {
	return func(c *gin.Context) {
		httpRequestsInFlight.Add(1)
		defer httpRequestsInFlight.Add(-1)

		c.Next()

		status := c.Writer.Status()
		switch {
		case status >= http.StatusInternalServerError:
			httpRequests5xx.Add(1)
		case status >= http.StatusBadRequest:
			httpRequests4xx.Add(1)
		case status >= http.StatusMultipleChoices:
			httpRequests3xx.Add(1)
		default:
			httpRequests2xx.Add(1)
		}
	}
}

// Health 健康检查
// @Summary 健康检查
// @Description 检查服务是否正常运行，可用于负载均衡存活探测
// @Tags health
// @Produce json
// @Success 200 {object} response.Any{data=string} "服务正常"
// @Router /api/health [get]
func Health(c *gin.Context) {
	c.JSON(http.StatusOK, response.OKNil())
}

// Readyz 就绪检查
// @Summary 服务就绪检查
// @Description 检查进程未处于关闭阶段且数据库/Redis 依赖连通，用于负载均衡就绪探测
// @Tags health
// @Produce json
// @Success 200 {object} response.Any "服务就绪"
// @Failure 503 {object} response.Any "服务未就绪或正在关闭"
// @Router /readyz [get]
func Readyz(c *gin.Context) {
	ok, reason := checkReadiness(c.Request.Context())
	if !ok {
		response.AbortWithError(c, http.StatusServiceUnavailable, reason)
		return
	}
	c.JSON(http.StatusOK, response.OK(gin.H{"status": "ready"}))
}

func checkReadiness(ctx context.Context) (bool, string) {
	if lifecycle.ShuttingDown() {
		return false, "service shutting down"
	}
	checkCtx, cancel := context.WithTimeout(ctx, readinessCheckTimeout)
	defer cancel()

	gormDB := db.DB(checkCtx)
	if gormDB == nil {
		return false, databaseUnavailableReason
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		logger.WarnF(checkCtx, "[Readyz] failed to obtain sql.DB handle: %v", err)
		return false, databaseUnavailableReason
	}
	if err := sqlDB.PingContext(checkCtx); err != nil {
		logger.WarnF(checkCtx, "[Readyz] database ping failed: %v", err)
		return false, databaseUnavailableReason
	}

	if config.Config != nil && config.Config.Redis.Enabled {
		if db.Redis == nil {
			return false, "redis unavailable"
		}
		if err := db.Redis.Ping(checkCtx).Err(); err != nil {
			logger.WarnF(checkCtx, "[Readyz] redis ping failed: %v", err)
			return false, "redis unavailable"
		}
	}
	return true, "ready"
}

// Metrics emits runtime, database pool, Redis pool, and batch writer metrics in Prometheus text exposition format.
func Metrics(c *gin.Context) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	ready, _ := checkReadiness(c.Request.Context())
	readyVal := 0
	if ready {
		readyVal = 1
	}

	var b strings.Builder
	writeGauge(&b, "process_uptime_seconds", "Seconds since the OpenFlare process started.", time.Since(processStartedAt).Seconds())
	writeGauge(&b, "go_goroutines", "Number of goroutines that currently exist.", float64(runtime.NumGoroutine()))
	writeGauge(&b, "go_memstats_alloc_bytes", "Number of bytes allocated and still in use.", float64(mem.Alloc))
	writeGauge(&b, "go_memstats_heap_inuse_bytes", "Number of heap bytes that are in use.", float64(mem.HeapInuse))
	writeGauge(&b, "go_memstats_sys_bytes", "Number of bytes obtained from system.", float64(mem.Sys))

	writeGauge(&b, "openflare_ready", "Whether this instance is ready to serve traffic (1 = ready, 0 = not ready).", float64(readyVal))
	writeGauge(&b, "openflare_http_requests_in_flight", "Current number of in-flight HTTP requests.", float64(httpRequestsInFlight.Load()))

	b.WriteString("# HELP openflare_http_requests_total Total HTTP requests handled by status class.\n")
	b.WriteString("# TYPE openflare_http_requests_total counter\n")
	fmt.Fprintf(&b, "openflare_http_requests_total{status_class=\"2xx\"} %d\n", httpRequests2xx.Load())
	fmt.Fprintf(&b, "openflare_http_requests_total{status_class=\"3xx\"} %d\n", httpRequests3xx.Load())
	fmt.Fprintf(&b, "openflare_http_requests_total{status_class=\"4xx\"} %d\n", httpRequests4xx.Load())
	fmt.Fprintf(&b, "openflare_http_requests_total{status_class=\"5xx\"} %d\n", httpRequests5xx.Load())

	if gormDB := db.DB(c.Request.Context()); gormDB != nil {
		if sqlDB, err := gormDB.DB(); err == nil {
			stats := sqlDB.Stats()
			writeGauge(&b, "openflare_db_connections_open", "Number of established relational DB connections.", float64(stats.OpenConnections))
			writeGauge(&b, "openflare_db_connections_in_use", "Number of relational DB connections currently in use.", float64(stats.InUse))
			writeGauge(&b, "openflare_db_connections_idle", "Number of idle relational DB connections.", float64(stats.Idle))
		}
	}

	if db.Redis != nil {
		poolStats := db.Redis.PoolStats()
		writeCounter(&b, "openflare_redis_pool_hits_total", "Total number of times a free Redis connection was found in the pool.", float64(poolStats.Hits))
		writeCounter(&b, "openflare_redis_pool_misses_total", "Total number of times a free Redis connection was not found in the pool.", float64(poolStats.Misses))
		writeGauge(&b, "openflare_redis_pool_total_conns", "Total number of Redis connections in the pool.", float64(poolStats.TotalConns))
		writeGauge(&b, "openflare_redis_pool_idle_conns", "Number of idle Redis connections in the pool.", float64(poolStats.IdleConns))
	}

	bwStats := collectBatchWriterStats()
	if len(bwStats) > 0 {
		b.WriteString("# HELP openflare_batchwriter_queue_depth Current queued entries per ClickHouse batch writer.\n")
		b.WriteString("# TYPE openflare_batchwriter_queue_depth gauge\n")
		for _, stat := range bwStats {
			fmt.Fprintf(&b, "openflare_batchwriter_queue_depth{writer=%q} %d\n", stat.Name, stat.Depth)
		}
		writeWriterGauges(&b, bwStats)
		b.WriteString("# HELP openflare_batchwriter_dropped_total Total dropped entries per ClickHouse batch writer.\n")
		b.WriteString("# TYPE openflare_batchwriter_dropped_total counter\n")
		for _, stat := range bwStats {
			fmt.Fprintf(&b, "openflare_batchwriter_dropped_total{writer=%q} %d\n", stat.Name, stat.Drops)
		}
		b.WriteString("# HELP openflare_batchwriter_flush_errors_total Total flush failures per ClickHouse batch writer.\n")
		b.WriteString("# TYPE openflare_batchwriter_flush_errors_total counter\n")
		for _, stat := range bwStats {
			fmt.Fprintf(&b, "openflare_batchwriter_flush_errors_total{writer=%q} %d\n", stat.Name, stat.FlushErrors)
		}
	}

	c.Data(http.StatusOK, "text/plain; version=0.0.4; charset=utf-8", []byte(b.String()))
}

func writeWriterGauges(b *strings.Builder, stats []analytics.BatchWriterStats) {
	b.WriteString("# HELP openflare_batchwriter_running Whether the local writer pipeline is running.\n# TYPE openflare_batchwriter_running gauge\n")
	for _, stat := range stats {
		running := 0
		if stat.Running {
			running = 1
		}
		fmt.Fprintf(b, "openflare_batchwriter_running{writer=%q} %d\n", stat.Name, running)
	}
	b.WriteString("# HELP openflare_batchwriter_buffered_bytes Retained data bytes including in-flight work.\n# TYPE openflare_batchwriter_buffered_bytes gauge\n")
	for _, stat := range stats {
		if stat.MeasuresBacklog {
			fmt.Fprintf(b, "openflare_batchwriter_buffered_bytes{writer=%q} %d\n", stat.Name, stat.BufferedBytes)
		}
	}
	b.WriteString("# HELP openflare_batchwriter_oldest_milliseconds Age of oldest buffered entry including in-flight work.\n# TYPE openflare_batchwriter_oldest_milliseconds gauge\n")
	for _, stat := range stats {
		if stat.MeasuresBacklog {
			fmt.Fprintf(b, "openflare_batchwriter_oldest_milliseconds{writer=%q} %d\n", stat.Name, stat.OldestMS)
		}
	}
}

func writeGauge(b *strings.Builder, name, help string, value float64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s gauge\n%s %g\n", name, help, name, name, value)
}

func writeCounter(b *strings.Builder, name, help string, value float64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s counter\n%s %g\n", name, help, name, name, value)
}
