// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package status

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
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

type sqliteExportHandle struct {
	dir     string
	file    *os.File
	size    int64
	modTime time.Time
}

func (h *sqliteExportHandle) close(ctx context.Context) {
	if h.file != nil {
		if err := h.file.Close(); err != nil {
			logger.WarnF(ctx, "[db-export] close SQLite snapshot file failed: %v", err)
		}
	}
	if h.dir != "" {
		if err := os.RemoveAll(h.dir); err != nil {
			logger.ErrorF(ctx, "[db-export] remove temporary directory failed: %v", err)
		}
	}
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

func openSQLiteExportSnapshot(ctx context.Context) (*sqliteExportHandle, error) {
	dir, err := os.MkdirTemp("", "openflare-db-export-*")
	if err != nil {
		return nil, newInternalError(errDBExportCreateTemp, err)
	}
	handle := &sqliteExportHandle{dir: dir}

	snapshotPath := filepath.Join(dir, "openflare.db")
	if err := repository.ExportSQLiteSnapshot(ctx, snapshotPath); err != nil {
		handle.close(ctx)
		return nil, newInternalError(errDBExportSnapshotFailed, err)
	}

	f, err := os.Open(snapshotPath) //nolint:gosec // snapshotPath is generated in a private temporary directory, not from user input
	if err != nil {
		handle.close(ctx)
		return nil, newInternalError(errDBExportOpenFailed, err)
	}
	handle.file = f

	fi, err := f.Stat()
	if err != nil {
		handle.close(ctx)
		return nil, newInternalError(errDBExportStatFailed, err)
	}
	handle.size = fi.Size()
	handle.modTime = fi.ModTime()
	return handle, nil
}

func streamPostgresExport(ctx context.Context, writeHeaders func(fileName string), stdout io.Writer) error {
	pgDumpPath, err := exec.LookPath("pg_dump")
	if err != nil {
		return newInternalError(errPgDumpUnavailable, err)
	}

	dbCfg := config.Config.Database
	args := []string{
		"--no-password",
		"-h", dbCfg.Host,
		"-p", strconv.Itoa(dbCfg.Port),
		"-U", dbCfg.Username,
		dbCfg.Database,
	}

	cmd := exec.CommandContext(ctx, pgDumpPath, args...) //nolint:gosec // pgDumpPath is looked up on PATH; args come from database config
	if dbCfg.Password != "" {
		cmd.Env = append(os.Environ(), "PGPASSWORD="+dbCfg.Password)
	} else {
		cmd.Env = os.Environ()
	}

	fileName := fmt.Sprintf("openflare_%s.sql", time.Now().Format("20060102_150405"))
	writeHeaders(fileName)
	cmd.Stdout = stdout
	cmd.Stderr = nil // Ignore stderr so stream body stays valid SQL output.

	if err := cmd.Run(); err != nil {
		// Response headers have already been flushed; record failure in structured logs.
		logger.ErrorF(ctx, "[db-export] pg_dump failed: %v", err)
	}
	return nil
}
