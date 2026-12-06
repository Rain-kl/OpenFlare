// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package status

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	databaseExportTaskType = "database_export"
	databaseExportTimeout  = 6 * time.Hour
)

// RegisterTasks registers database export for the API, worker and scheduler.
func RegisterTasks() {
	task.RegisterAll(task.Definition{
		Type:    model.DatabaseExportTask,
		Handler: &databaseExportHandler{},
		Meta: task.TaskMeta{
			Type:        databaseExportTaskType,
			AsynqTask:   model.DatabaseExportTask,
			Name:        "Export database backup",
			Description: "Export the primary database to storage for download",
			Queue:       task.QueueDefault,
			Timeout:     databaseExportTimeout,
			Retryable:   true,
		},
	})
}

type databaseExportHandler struct{}

func (*databaseExportHandler) Execute(ctx context.Context, _ []byte) (*task.TaskResult, error) {
	task.AppendLog(ctx, "Generating database backup")
	handle, extension, err := prepareDatabaseExport(ctx)
	if err != nil {
		return nil, fmt.Errorf("prepare database backup: %w", err)
	}
	defer handle.close(ctx)

	hash := sha256.New()
	if _, err := io.Copy(hash, handle.file); err != nil {
		return nil, fmt.Errorf("hash database backup: %w", err)
	}
	if _, err := handle.file.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewind database backup: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	filename := databaseExportName(extension)
	task.AppendLog(ctx, "Saving %s to storage (%d bytes)", filename, handle.size)
	result, err := upload.Ingest(ctx, upload.IngestRequest{
		Reader:             handle.file,
		Size:               handle.size,
		FileName:           filename,
		MimeType:           "application/octet-stream",
		Extension:          extension,
		Hash:               hex.EncodeToString(hash.Sum(nil)),
		Type:               model.DatabaseBackupUploadType,
		Status:             model.UploadStatusPending,
		Policy:             upload.PolicyCreate,
		SkipExtensionCheck: true,
	})
	if err != nil {
		return nil, fmt.Errorf("store database backup: %w", err)
	}
	task.AppendLog(ctx, "Database backup ready (upload ID %d)", result.Upload.ID)
	return &task.TaskResult{Message: "Database backup saved: " + filename}, nil
}

func databaseExportName(extension string) string {
	return "openflare_" + time.Now().UTC().Format("20060102_150405") + "." + extension
}

func prepareDatabaseExport(ctx context.Context) (*databaseExportFile, string, error) {
	if !config.Config.Database.Enabled {
		handle, err := openSQLiteExportSnapshot(ctx)
		return handle, "db", err
	}
	dir, err := os.MkdirTemp("", "openflare-db-export-*")
	if err != nil {
		return nil, "", err
	}
	handle := &databaseExportFile{dir: dir}
	if err := handle.dumpPostgres(ctx); err != nil {
		handle.close(ctx)
		return nil, "", err
	}
	return handle, "sql", nil
}

func (h *databaseExportFile) dumpPostgres(ctx context.Context) error {
	file, err := os.CreateTemp(h.dir, "openflare-*.sql")
	if err != nil {
		return err
	}
	h.file = file
	cmd, err := postgresDumpCommand(ctx, file)
	if err != nil {
		return err
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pg_dump failed: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	h.size = info.Size()
	if h.size == 0 {
		return fmt.Errorf("pg_dump produced an empty file")
	}
	_, err = file.Seek(0, io.SeekStart)
	return err
}

type databaseExportFile struct {
	dir     string
	file    *os.File
	size    int64
	modTime time.Time
}

func (h *databaseExportFile) close(ctx context.Context) {
	if h.file != nil {
		if err := h.file.Close(); err != nil {
			logger.WarnF(ctx, "[db-export] close database export file failed: %v", err)
		}
	}
	if h.dir != "" {
		if err := os.RemoveAll(h.dir); err != nil {
			logger.ErrorF(ctx, "[db-export] remove temporary directory failed: %v", err)
		}
	}
}

func openSQLiteExportSnapshot(ctx context.Context) (*databaseExportFile, error) {
	dir, err := os.MkdirTemp("", "openflare-db-export-*")
	if err != nil {
		return nil, newInternalError(errDBExportCreateTemp, err)
	}
	handle := &databaseExportFile{dir: dir}

	snapshotPath := filepath.Join(dir, "openflare.db")
	if err := db.ExportSQLiteSnapshot(ctx, snapshotPath); err != nil {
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

func postgresDumpCommand(ctx context.Context, stdout io.Writer) (*exec.Cmd, error) {
	pgDumpPath, err := exec.LookPath("pg_dump")
	if err != nil {
		return nil, newInternalError(errPgDumpUnavailable, err)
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
	cmd.Env = os.Environ()
	if dbCfg.Password != "" {
		cmd.Env = append(cmd.Env, "PGPASSWORD="+dbCfg.Password)
	}
	if dbCfg.SSLMode != "" {
		cmd.Env = append(cmd.Env, "PGSSLMODE="+dbCfg.SSLMode)
	}
	cmd.Stdout = stdout
	return cmd, nil
}

func streamPostgresExport(ctx context.Context, writeHeaders func(string), stdout io.Writer) error {
	cmd, err := postgresDumpCommand(ctx, stdout)
	if err != nil {
		return err
	}
	writeHeaders(databaseExportName("sql"))
	if err := cmd.Run(); err != nil {
		logger.ErrorF(ctx, "[db-export] pg_dump failed: %v", err)
	}
	return nil
}
