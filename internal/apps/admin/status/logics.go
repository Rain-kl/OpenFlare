// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package status

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

// startTime 记录服务启动时间
var startTime = time.Now()

const (
	hoursInDay      = 24
	minutesInHour   = 60
	secondsInMinute = 60
	nanosPerSecond  = 1e9
)

// SystemStatusResponse 系统状态响应结构体
type SystemStatusResponse struct {
	Uptime       string `json:"uptime"`
	NumGoroutine int    `json:"num_goroutine"`
	Alloc        string `json:"alloc"`
	TotalAlloc   string `json:"total_alloc"`
	Sys          string `json:"sys"`
	Lookups      uint64 `json:"lookups"`
	Mallocs      uint64 `json:"mallocs"`
	Frees        uint64 `json:"frees"`
	HeapAlloc    string `json:"heap_alloc"`
	HeapSys      string `json:"heap_sys"`
	HeapIdle     string `json:"heap_idle"`
	HeapInuse    string `json:"heap_inuse"`
	HeapReleased string `json:"heap_released"`
	HeapObjects  uint64 `json:"heap_objects"`
	StackInuse   string `json:"stack_inuse"`
	StackSys     string `json:"stack_sys"`
	MSpanInuse   string `json:"mspan_inuse"`
	MSpanSys     string `json:"mspan_sys"`
	MCacheInuse  string `json:"mcache_inuse"`
	MCacheSys    string `json:"mcache_sys"`
	BuckHashSys  string `json:"buck_hash_sys"`
	GCSys        string `json:"gc_sys"`
	OtherSys     string `json:"other_sys"`
	NextGC       string `json:"next_gc"`
	LastGCTime   string `json:"last_gc_time"`
	PauseTotalNs string `json:"pause_total_ns"`
	LastPause    string `json:"last_pause"`
	NumGC        uint32 `json:"num_gc"`
}

// DatabaseInfoResponse 数据库信息响应结构体
type DatabaseInfoResponse struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

// formatDuration 格式化时间持续时间
func formatDuration(d time.Duration) string {
	days := int(d.Hours()) / hoursInDay
	hours := int(d.Hours()) % hoursInDay
	minutes := int(d.Minutes()) % minutesInHour
	seconds := int(d.Seconds()) % secondsInMinute

	var parts []string
	for _, part := range []struct {
		value int
		unit  string
	}{{days, "day"}, {hours, "hour"}, {minutes, "minute"}, {seconds, "second"}} {
		if part.value > 0 || (part.unit == "second" && len(parts) == 0) {
			unit := part.unit
			if part.value != 1 {
				unit += "s"
			}
			parts = append(parts, fmt.Sprintf("%d %s", part.value, unit))
		}
	}
	return strings.Join(parts, " ")
}

// CollectSystemStatus returns current Go runtime memory and goroutine metrics.
func CollectSystemStatus() SystemStatusResponse {
	return collectSystemStatus()
}

func collectSystemStatus() SystemStatusResponse {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	var lastGCTime string
	switch {
	case m.LastGC > 0 && m.LastGC <= math.MaxInt64:
		lastGCTime = formatDuration(time.Since(time.Unix(0, int64(m.LastGC))))
	case m.LastGC > 0:
		lastGCTime = "Unknown"
	default:
		lastGCTime = "None"
	}

	lastPause := "0.000s"
	if m.NumGC > 0 {
		lastPause = fmt.Sprintf("%.3fs", float64(m.PauseNs[(m.NumGC-1)%256])/nanosPerSecond)
	}

	return SystemStatusResponse{
		Uptime:       formatDuration(time.Since(startTime)),
		NumGoroutine: runtime.NumGoroutine(),
		Alloc:        util.FormatBinaryBytes(m.Alloc),
		TotalAlloc:   util.FormatBinaryBytes(m.TotalAlloc),
		Sys:          util.FormatBinaryBytes(m.Sys),
		Lookups:      m.Lookups,
		Mallocs:      m.Mallocs,
		Frees:        m.Frees,
		HeapAlloc:    util.FormatBinaryBytes(m.HeapAlloc),
		HeapSys:      util.FormatBinaryBytes(m.HeapSys),
		HeapIdle:     util.FormatBinaryBytes(m.HeapIdle),
		HeapInuse:    util.FormatBinaryBytes(m.HeapInuse),
		HeapReleased: util.FormatBinaryBytes(m.HeapReleased),
		HeapObjects:  m.HeapObjects,
		StackInuse:   util.FormatBinaryBytes(m.StackInuse),
		StackSys:     util.FormatBinaryBytes(m.StackSys),
		MSpanInuse:   util.FormatBinaryBytes(m.MSpanInuse),
		MSpanSys:     util.FormatBinaryBytes(m.MSpanSys),
		MCacheInuse:  util.FormatBinaryBytes(m.MCacheInuse),
		MCacheSys:    util.FormatBinaryBytes(m.MCacheSys),
		BuckHashSys:  util.FormatBinaryBytes(m.BuckHashSys),
		GCSys:        util.FormatBinaryBytes(m.GCSys),
		OtherSys:     util.FormatBinaryBytes(m.OtherSys),
		NextGC:       util.FormatBinaryBytes(m.NextGC),
		LastGCTime:   lastGCTime,
		PauseTotalNs: fmt.Sprintf("%.1fs", float64(m.PauseTotalNs)/nanosPerSecond),
		LastPause:    lastPause,
		NumGC:        m.NumGC,
	}
}

func getDatabaseInfo(ctx context.Context) DatabaseInfoResponse {
	if !config.Config.Database.Enabled {
		return getSQLiteInfo(ctx)
	}
	return getPostgresInfo(ctx)
}

func getSQLiteInfo(ctx context.Context) DatabaseInfoResponse {
	info := DatabaseInfoResponse{
		Type:    "sqlite",
		Name:    db.SQLitePath(),
		Version: "SQLite",
	}
	gormDB := db.DB(ctx)
	if gormDB == nil {
		return info
	}
	var ver string
	if err := gormDB.Raw("SELECT sqlite_version()").Scan(&ver).Error; err == nil && ver != "" {
		info.Version = "SQLite " + ver
	}
	return info
}

func getPostgresInfo(ctx context.Context) DatabaseInfoResponse {
	info := DatabaseInfoResponse{
		Type:    "postgres",
		Name:    config.Config.Database.Database,
		Version: "PostgreSQL",
	}
	gormDB := db.DB(ctx)
	if gormDB == nil {
		return info
	}
	var ver string
	if err := gormDB.Raw("SELECT version()").Scan(&ver).Error; err == nil && ver != "" {
		info.Version = ver
	}
	return info
}
