// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package status

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestDatabaseExportTaskStoresPrivateBackupAndCleanupReclaimsIt(t *testing.T) {
	database, redis, cleanup := testhelper.SetupTestEnvironment(t)
	t.Cleanup(cleanup)
	require.NoError(t, database.AutoMigrate(&model.ComputeProject{}, &model.ComputeDeployment{}, &model.ComputeTarget{}, &model.ComputePreparation{}))
	require.NoError(t, database.Exec("CREATE TABLE export_probe (value TEXT)").Error)
	require.NoError(t, database.Exec("INSERT INTO export_probe VALUES (?)", "consistent snapshot").Error)

	originalDatabaseConfig := config.Config.Database
	config.Config.Database.Enabled = false
	t.Cleanup(func() { config.Config.Database = originalDatabaseConfig })

	storage := objectstore.DefaultConfig()
	storage.Local.Root = t.TempDir()
	raw, err := json.Marshal(storage)
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyStorageConfig, string(raw)))
	objectstore.ResetCache()
	t.Cleanup(objectstore.ResetCache)

	RegisterTasks()
	redisOpt := asynq.RedisClientOpt{Addr: redis.Addr()}
	client := asynq.NewClient(redisOpt)
	previousClient := task.AsynqClient
	task.AsynqClient = client
	t.Cleanup(func() {
		task.AsynqClient = previousClient
		require.NoError(t, client.Close())
	})

	id, err := task.DispatchTask(ctx, databaseExportTaskType, nil, "manual")
	require.NoError(t, err)
	queued, err := repository.GetTaskExecutionByTaskID(ctx, id)
	require.NoError(t, err)
	require.Equal(t, model.TaskExecutionStatusPending, queued.Status)
	inspector := asynq.NewInspector(redisOpt)
	t.Cleanup(func() { require.NoError(t, inspector.Close()) })
	info, err := inspector.GetTaskInfo(task.QueueDefault, id)
	require.NoError(t, err)
	require.Equal(t, databaseExportTimeout, info.Timeout)

	server := asynq.NewServer(redisOpt, asynq.Config{
		Concurrency:       1,
		TaskCheckInterval: 10 * time.Millisecond,
		ShutdownTimeout:   time.Second,
	})
	require.NoError(t, server.Start(asynq.HandlerFunc(task.ProcessTask)))
	t.Cleanup(server.Shutdown)
	require.Eventually(t, func() bool {
		execution, err := repository.GetTaskExecutionByTaskID(ctx, id)
		return err == nil && execution.Status == model.TaskExecutionStatusSucceeded
	}, 5*time.Second, 20*time.Millisecond)

	_, records, err := repository.ListUploads(ctx, repository.UploadListFilter{
		Type: model.DatabaseBackupUploadType, Page: 1, PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, records, 1)
	backup := records[0]
	require.Equal(t, model.UploadStatusPending, backup.Status)
	require.Zero(t, backup.AccessMode)
	_, err = repository.FindReusableUploadByHash(ctx, backup.Hash, backup.FileSize)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware(), sessions.Sessions("test", cookie.NewStore([]byte("export-test-cookie-key"))))
	router.GET("/f/:id", upload.ServeFileByID)
	router.GET("/user-download/:id", func(c *gin.Context) {
		oauth.SetToContext(c, oauth.UserObjKey, &model.User{ID: 20})
		upload.DownloadFile(c)
	})
	router.GET("/download/:id", func(c *gin.Context) {
		oauth.SetToContext(c, oauth.UserObjKey, &model.User{ID: 10, IsAdmin: true})
		upload.DownloadFile(c)
	})
	fileID := strconv.FormatUint(backup.ID, 10)
	denied := httptest.NewRecorder()
	router.ServeHTTP(denied, httptest.NewRequest(http.MethodGet, "/f/"+fileID, nil))
	require.Equal(t, http.StatusUnauthorized, denied.Code)
	denied = httptest.NewRecorder()
	router.ServeHTTP(denied, httptest.NewRequest(http.MethodGet, "/user-download/"+fileID, nil))
	require.Equal(t, http.StatusUnauthorized, denied.Code)
	downloaded := httptest.NewRecorder()
	router.ServeHTTP(downloaded, httptest.NewRequest(http.MethodGet, "/download/"+fileID, nil))
	require.Equal(t, http.StatusOK, downloaded.Code)
	require.Equal(t, "private, no-store", downloaded.Header().Get("Cache-Control"))
	snapshotPath := filepath.Join(t.TempDir(), "download.db")
	require.NoError(t, os.WriteFile(snapshotPath, downloaded.Body.Bytes(), 0o600))
	snapshot, err := gorm.Open(sqlite.Open(snapshotPath), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := snapshot.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	var value string
	require.NoError(t, snapshot.Raw("SELECT value FROM export_probe").Scan(&value).Error)
	require.Equal(t, "consistent snapshot", value)

	require.NoError(t, database.Model(&backup).Update("created_at", time.Now().Add(-2*time.Hour)).Error)
	_, err = (&upload.SystemCleanupHandler{}).Execute(ctx, nil)
	require.NoError(t, err)
	_, err = repository.GetActiveUploadByID(ctx, backup.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = os.Stat(filepath.Join(storage.Local.Root, backup.FilePath))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestDatabaseExportRejectsPartialPostgresDump(t *testing.T) {
	previous := config.Config.Database
	config.Config.Database.Enabled = true
	t.Cleanup(func() { config.Config.Database = previous })
	directory := t.TempDir()
	t.Setenv("PATH", directory)
	t.Setenv("TMPDIR", directory)
	require.NoError(t, os.WriteFile(filepath.Join(directory, "pg_dump"), []byte("#!/bin/sh\nprintf 'partial SQL'\nexit 1\n"), 0o700))

	result, err := (&databaseExportHandler{}).Execute(t.Context(), nil)
	require.Nil(t, result)
	require.ErrorContains(t, err, "pg_dump failed")
	entries, err := os.ReadDir(directory)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "pg_dump", entries[0].Name())
}
