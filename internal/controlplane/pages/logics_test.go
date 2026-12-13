// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pages

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPagesTestDB(t *testing.T) func() {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(
		&fixtures.User{},
		&model.Upload{},
		&model.UploadStat{},
		&model.TaskExecution{},
		&store.PagesProject{},
		&store.PagesDeployment{},
		&store.PagesDeploymentFile{},
		&store.PagesProjectSource{},
		&store.PagesProjectSourceRuntime{},
		&fixtures.ConfigVersion{},
		&model.SystemConfig{},
	))
	require.NoError(t, sqliteDB.Create(&fixtures.User{
		ID:       999,
		Username: "system",
		Password: "*",
		Nickname: "系统",
		IsActive: true,
	}).Error)
	require.NoError(t, sqliteDB.Create([]model.SystemConfig{
		{
			Key:         model.ConfigKeyPagesMaxPackageSizeMB,
			Value:       "100",
			Type:        "business",
			Description: "Pages 部署包上传大小上限（MiB）",
		},
		{
			Key:         model.ConfigKeyPagesMaxHistoryCount,
			Value:       "0", // unlimited for existing tests
			Type:        "business",
			Description: "Pages 每个项目最大历史部署保留数（0 表示不限制）",
		},
	}).Error)

	db.SetDB(sqliteDB)
	// Clear process-global system config RAM cache so tests do not see stale values.
	_ = settings.InvalidateSystemConfigCache(context.Background(), model.ConfigKeyPagesMaxPackageSizeMB)
	_ = settings.InvalidateSystemConfigCache(context.Background(), model.ConfigKeyPagesMaxHistoryCount)
	return func() {
		db.SetDB(nil)
	}
}

func setupPagesStorageMock(t *testing.T) (restore func(), disable func()) {
	t.Helper()
	mockFiles := make(map[string][]byte)
	restore = objectstore.MockStorage(
		func(_ context.Context, key string, body io.Reader, _ int64, _ string) error {
			data, err := io.ReadAll(body)
			if err != nil {
				return err
			}
			mockFiles[key] = data
			return nil
		},
		func(_ context.Context, key string) (*objectstore.Object, error) {
			data, ok := mockFiles[key]
			if !ok {
				return nil, os.ErrNotExist
			}
			return &objectstore.Object{
				Body:          io.NopCloser(bytes.NewReader(data)),
				ContentLength: int64(len(data)),
				ContentType:   "application/zip",
			}, nil
		},
		func(_ context.Context, key string) error {
			delete(mockFiles, key)
			return nil
		},
	)
	objectstore.IsEnabledFunc = func() bool { return true }
	objectstore.ResetCache()
	disable = func() {
		objectstore.IsEnabledFunc = func() bool { return false }
		objectstore.ResetCache()
		restore()
	}
	return restore, disable
}

func TestCreateProject(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	ctx := context.Background()

	project, err := CreateProject(ctx, Input{
		Name:               "Marketing Site",
		Slug:               "marketing-site",
		Description:        "public site",
		Enabled:            true,
		SPAFallbackEnabled: true,
		SPAFallbackPath:    "/index.html",
		EntryFile:          "index.html",
	})
	require.NoError(t, err)
	assert.NotZero(t, project.ID)
	assert.Equal(t, "Marketing Site", project.Name)
	assert.Equal(t, "marketing-site", project.Slug)
	assert.Equal(t, "public site", project.Description)
	assert.True(t, project.Enabled)
	assert.True(t, project.SPAFallbackEnabled)
	assert.Equal(t, "/index.html", project.SPAFallbackPath)
	assert.Equal(t, "index.html", project.EntryFile)
	assert.Equal(t, int64(0), project.DeploymentCount)

	_, err = CreateProject(ctx, Input{
		Name: "Duplicate Slug",
		Slug: "marketing-site",
	})
	require.Error(t, err)
	assert.Equal(t, errPagesSlugExists, err.Error())
}

func TestCreateProjectRejectsUnsafeFallbackPath(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	ctx := context.Background()

	_, err := CreateProject(ctx, Input{
		Name:               "Unsafe Fallback",
		Slug:               "unsafe-fallback",
		Enabled:            true,
		SPAFallbackEnabled: true,
		SPAFallbackPath:    "/index.html; proxy_pass http://evil",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fallback path")
}

func TestCreateProjectRejectsUnsafeContentPaths(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	ctx := context.Background()

	rootDirs := []string{"/public", "public/../dist", "C:/public", `public\\dist`, "./public", "public\x00dist"}
	for index, rootDir := range rootDirs {
		_, err := CreateProject(ctx, Input{
			Name:      fmt.Sprintf("Unsafe Root %d", index),
			Slug:      fmt.Sprintf("unsafe-root-%d", index),
			RootDir:   rootDir,
			EntryFile: "index.html",
		})
		require.Error(t, err, rootDir)
	}

	entryFiles := []string{"/index.html", "../index.html", "C:/index.html", `public\\index.html`, "./index.html", "index.html;bad"}
	for index, entryFile := range entryFiles {
		_, err := CreateProject(ctx, Input{
			Name:      fmt.Sprintf("Unsafe Entry %d", index),
			Slug:      fmt.Sprintf("unsafe-entry-%d", index),
			EntryFile: entryFile,
		})
		require.Error(t, err, entryFile)
	}
}

func TestUpdateProjectValidatesActiveDeploymentEntry(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	project, err := CreateProject(ctx, Input{
		Name:      "Content Root",
		Slug:      "content-root",
		Enabled:   true,
		EntryFile: "index.html",
	})
	require.NoError(t, err)
	deployment, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "site.zip", testPagesZip(t, map[string]string{
		"index.html":      "root",
		"dist/index.html": "dist",
	})), "user:1")
	require.NoError(t, err)
	staleCandidate, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "stale.zip", testPagesZip(t, map[string]string{
		"index.html": "stale",
	})), "user:1")
	require.NoError(t, err)
	_, err = ActivateDeployment(ctx, project.ID, deployment.ID)
	require.NoError(t, err)

	updated, err := UpdateProject(ctx, project.ID, Input{
		Name:      project.Name,
		Slug:      project.Slug,
		Enabled:   true,
		RootDir:   "dist",
		EntryFile: "index.html",
	})
	require.NoError(t, err)
	assert.Equal(t, "dist", updated.RootDir)

	_, err = ActivateDeployment(ctx, project.ID, staleCandidate.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), errPagesEntryFileMissing)

	_, err = UpdateProject(ctx, project.ID, Input{
		Name:      project.Name,
		Slug:      project.Slug,
		Enabled:   true,
		RootDir:   "missing",
		EntryFile: "index.html",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), errPagesEntryFileMissing)

	stored, err := store.GetPagesProjectByID(ctx, project.ID)
	require.NoError(t, err)
	assert.Equal(t, "dist", stored.RootDir)
	assert.Equal(t, "index.html", stored.EntryFile)
}

func TestUploadDeploymentAcceptsZeroByteFiles(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	project, err := CreateProject(ctx, Input{
		Name:    "Zero Byte Site",
		Slug:    "zero-byte-site",
		Enabled: true,
	})
	require.NoError(t, err)

	deployment, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "site.zip", testPagesZip(t, map[string]string{
		"index.html": "ok",
		".gitkeep":   "",
	})), "root")
	require.NoError(t, err)
	assert.Equal(t, 2, deployment.FileCount)
}

func TestUploadDeploymentStoresPackageInUploadFramework(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	project, err := CreateProject(ctx, Input{
		Name:    "Upload Framework Site",
		Slug:    "upload-framework-site",
		Enabled: true,
	})
	require.NoError(t, err)

	deployment, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "site.zip", testPagesZip(t, map[string]string{
		"index.html": "ok",
	})), "root")
	require.NoError(t, err)
	assert.NotZero(t, deployment.UploadID)

	storedDeployment, err := store.GetPagesDeploymentByID(ctx, deployment.ID)
	require.NoError(t, err)
	assert.NotZero(t, storedDeployment.UploadID)
	assert.Empty(t, storedDeployment.ArtifactPath)

	var uploadCount int64
	require.NoError(t, db.DB(ctx).Model(&model.Upload{}).Count(&uploadCount).Error)
	assert.Equal(t, int64(1), uploadCount)
	var uploadRecord model.Upload
	require.NoError(t, db.DB(ctx).First(&uploadRecord, storedDeployment.UploadID).Error)
	assert.Equal(t, upload.ReservedPagesDeploymentType, uploadRecord.Type)
	assert.Equal(t, pagesIngestMarkerV2, uploadRecord.Metadata.Extra[pagesIngestMarkerKey])
	assert.Equal(t, fmt.Sprint(project.ID), uploadRecord.Metadata.Extra[pagesProjectIDMetadataKey])
	assert.NotContains(t, uploadRecord.Metadata.Extra, "project_slug")
	assert.NotContains(t, uploadRecord.Metadata.Extra, "format")
}

func TestOpenProjectLatestPackageHydratesLegacyArtifactPath(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	project, err := CreateProject(ctx, Input{
		Name:    "Legacy Site",
		Slug:    "openspeedtest",
		Enabled: true,
	})
	require.NoError(t, err)

	artifactDir := filepath.Join(t.TempDir(), "pages", "artifacts", project.Slug)
	require.NoError(t, os.MkdirAll(artifactDir, 0o755))
	artifactPath := filepath.Join(artifactDir, "legacy-checksum.zip")
	require.NoError(t, os.WriteFile(artifactPath, testPagesZip(t, map[string]string{"index.html": "legacy"}), 0o644))

	deployment := &store.PagesDeployment{
		ProjectID:        project.ID,
		DeploymentNumber: 1,
		Checksum:         "legacy-checksum",
		Status:           store.PagesDeploymentStatusUploaded,
		ArtifactPath:     artifactPath,
		FileCount:        1,
		TotalSize:        10,
		CreatedBy:        "test",
	}
	require.NoError(t, db.DB(ctx).Create(deployment).Error)
	require.NoError(t, db.DB(ctx).Create(&store.PagesDeploymentFile{
		DeploymentID: deployment.ID,
		Path:         "index.html",
		Size:         6,
		Checksum:     "legacy-checksum",
	}).Error)

	_, err = ActivateDeployment(ctx, project.ID, deployment.ID)
	require.NoError(t, err)

	require.NoError(t, db.DB(ctx).Create(&fixtures.ConfigVersion{
		Version:          "v2026-legacy",
		SnapshotJSON:     fmt.Sprintf(`{"routes":[{"upstream_type":"pages","pages_deployment":{"deployment_id":%d}}]}`, deployment.ID),
		SupportFilesJSON: "[]",
		Checksum:         "legacy-config-checksum",
		IsActive:         true,
		CreatedBy:        "test",
	}).Error)

	packageObj, err := OpenProjectLatestPackage(ctx, readTestActiveSnapshot, project.ID)
	require.NoError(t, err)
	defer packageObj.Body.Close()
	assert.Equal(t, fmt.Sprintf("pages-deployment-%d.zip", deployment.ID), packageObj.FileName)

	body, err := io.ReadAll(packageObj.Body)
	require.NoError(t, err)
	reader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	require.NoError(t, err)
	require.Len(t, reader.File, 1)
	assert.Equal(t, "index.html", reader.File[0].Name)

	storedDeployment, err := store.GetPagesDeploymentByID(ctx, deployment.ID)
	require.NoError(t, err)
	assert.NotZero(t, storedDeployment.UploadID)
	assert.Empty(t, storedDeployment.ArtifactPath)

	var uploadCount int64
	require.NoError(t, db.DB(ctx).Model(&model.Upload{}).Count(&uploadCount).Error)
	assert.Equal(t, int64(1), uploadCount)

	packageObj2, err := OpenProjectLatestPackage(ctx, readTestActiveSnapshot, project.ID)
	require.NoError(t, err)
	defer packageObj2.Body.Close()
	body2, err := io.ReadAll(packageObj2.Body)
	require.NoError(t, err)
	assert.Equal(t, body, body2)
}

func TestOpenProjectLatestPackageRequiresActiveConfigSnapshot(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	project, err := CreateProject(ctx, Input{
		Name:    "Published Site",
		Slug:    "published-site",
		Enabled: true,
	})
	require.NoError(t, err)

	deployment, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "site.zip", testPagesZip(t, map[string]string{
		"index.html": "ok",
	})), "root")
	require.NoError(t, err)

	_, err = ActivateDeployment(ctx, project.ID, deployment.ID)
	require.NoError(t, err)

	_, err = OpenProjectLatestPackage(ctx, readTestActiveSnapshot, project.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "active configuration")

	require.NoError(t, db.DB(ctx).Create(&fixtures.ConfigVersion{
		Version:          "v2026-001",
		SnapshotJSON:     fmt.Sprintf(`{"routes":[{"upstream_type":"pages","pages_deployment":{"deployment_id":%d}}]}`, deployment.ID),
		SupportFilesJSON: "[]",
		Checksum:         "test-checksum",
		IsActive:         true,
		CreatedBy:        "test",
	}).Error)

	packageObj, err := OpenProjectLatestPackage(ctx, readTestActiveSnapshot, project.ID)
	require.NoError(t, err)
	defer packageObj.Body.Close()
	assert.Equal(t, fmt.Sprintf("pages-deployment-%d.zip", deployment.ID), packageObj.FileName)

	metadata, err := GetProjectLatestPackageMetadata(ctx, readTestActiveSnapshot, project.ID)
	require.NoError(t, err)
	assert.Equal(t, deployment.ID, metadata.DeploymentID)
	assert.Equal(t, deployment.Checksum, metadata.Hash)

	body, err := io.ReadAll(packageObj.Body)
	require.NoError(t, err)
	reader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	require.NoError(t, err)
	require.Len(t, reader.File, 1)
	assert.Equal(t, "index.html", reader.File[0].Name)
}

func TestProjectLatestRequiresPublishedEnabledProjectAndCurrentPackage(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	project, err := CreateProject(ctx, Input{Name: "Gate", Slug: "gate", Enabled: true})
	require.NoError(t, err)
	d1, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "a.zip", testPagesZip(t, map[string]string{"index.html": "a"})), "root")
	require.NoError(t, err)
	d2, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "b.zip", testPagesZip(t, map[string]string{"index.html": "b"})), "root")
	require.NoError(t, err)
	_, err = ActivateDeployment(ctx, project.ID, d2.ID)
	require.NoError(t, err)

	// No active main config → reject.
	_, err = GetProjectLatestPackageMetadata(ctx, readTestActiveSnapshot, project.ID)
	require.Error(t, err)

	require.NoError(t, db.DB(ctx).Create(&fixtures.ConfigVersion{
		Version: "v-gate",
		SnapshotJSON: fmt.Sprintf(
			`{"routes":[{"upstream_type":"pages","pages_project_id":%d,"pages_deployment":{"project_id":%d,"deployment_id":%d}}]}`,
			project.ID, project.ID, d1.ID,
		),
		SupportFilesJSON: "[]",
		Checksum:         "c-gate",
		IsActive:         true,
		CreatedBy:        "test",
	}).Error)

	// The snapshot may still reference the previous deployment. Only the
	// current package is downloadable, even with the old package's ETag.
	stale, err := OpenPinnedProjectPackage(ctx, readTestActiveSnapshot, project.ID, fmt.Sprintf("%q", d1.Checksum), "")
	require.ErrorIs(t, err, ErrPackageVersionMismatch)
	require.Nil(t, stale.Body)

	metadata, err := GetProjectLatestPackageMetadata(ctx, readTestActiveSnapshot, project.ID)
	require.NoError(t, err)
	require.Equal(t, d2.ID, metadata.DeploymentID)
	require.Equal(t, d2.Checksum, metadata.Hash)
	current, err := OpenPinnedProjectPackage(ctx, readTestActiveSnapshot, project.ID, fmt.Sprintf("%q", metadata.Hash), "")
	require.NoError(t, err)
	require.NoError(t, current.Body.Close())
	require.Equal(t, fmt.Sprintf("pages-deployment-%d.zip", d2.ID), current.FileName)

	// Disabled project rejects.
	require.NoError(t, db.DB(ctx).Model(&store.PagesProject{}).Where("id = ?", project.ID).Update("enabled", false).Error)
	_, err = GetProjectLatestPackageMetadata(ctx, readTestActiveSnapshot, project.ID)
	require.Error(t, err)
	_, err = OpenProjectLatestPackage(ctx, readTestActiveSnapshot, project.ID)
	require.Error(t, err)
}

func testPagesZip(t *testing.T, files map[string]string) []byte {
	t.Helper()

	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, content := range files {
		file, err := writer.Create(name)
		require.NoError(t, err)
		_, err = file.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	return buffer.Bytes()
}

func TestUploadDeploymentAcceptsTarGz(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	project, err := CreateProject(ctx, Input{
		Name:    "TarGz Site",
		Slug:    "tar-gz-site",
		Enabled: true,
	})
	require.NoError(t, err)

	deployment, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "site.tar.gz", testPagesTarGz(t, map[string]string{
		"index.html": "tar-ok",
		"app.js":     "1",
	})), "root")
	require.NoError(t, err)
	assert.Equal(t, 2, deployment.FileCount)
	assert.NotZero(t, deployment.UploadID)
}

func TestSelectDeploymentsToPruneKeepsActiveAndNewest(t *testing.T) {
	// ids 4(newest) ... 1(oldest); active is oldest id=1; keep=2 → keep {1,4}, prune {3,2}
	deployments := []store.PagesDeployment{
		{ID: 4, ProjectID: 1},
		{ID: 3, ProjectID: 1},
		{ID: 2, ProjectID: 1},
		{ID: 1, ProjectID: 1},
	}
	toDelete := selectDeploymentsToPrune(deployments, 1, 0, 2)
	require.Len(t, toDelete, 2)
	assert.Equal(t, uint(3), toDelete[0].ID)
	assert.Equal(t, uint(2), toDelete[1].ID)

	// active is newest; keep=2 → keep {4,3}, prune {2,1}
	toDelete = selectDeploymentsToPrune(deployments, 4, 0, 2)
	require.Len(t, toDelete, 2)
	assert.Equal(t, uint(2), toDelete[0].ID)
	assert.Equal(t, uint(1), toDelete[1].ID)

	// no active; keep=2 → keep {4,3}
	toDelete = selectDeploymentsToPrune(deployments, 0, 0, 2)
	require.Len(t, toDelete, 2)
	assert.Equal(t, uint(2), toDelete[0].ID)
	assert.Equal(t, uint(1), toDelete[1].ID)

	// keep=1 with active → only active, prune the rest
	toDelete = selectDeploymentsToPrune(deployments, 2, 0, 1)
	require.Len(t, toDelete, 3)
	for _, item := range toDelete {
		assert.NotEqual(t, uint(2), item.ID)
	}

	// already within limit
	assert.Nil(t, selectDeploymentsToPrune(deployments[:2], 4, 0, 2))
	// unlimited
	assert.Nil(t, selectDeploymentsToPrune(deployments, 1, 0, 0))

	// history=1 temporarily preserves active plus the freshly uploaded candidate.
	toDelete = selectDeploymentsToPrune(deployments, 2, 4, 1)
	require.Len(t, toDelete, 2)
	assert.Equal(t, uint(3), toDelete[0].ID)
	assert.Equal(t, uint(1), toDelete[1].ID)
	assert.Equal(t, uint(4), resolveLatestCandidateID(deployments, 2, true))
	assert.Zero(t, resolveLatestCandidateID(deployments, 2, false))
}

func TestPruneProjectDeploymentHistory(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	require.NoError(t, db.DB(ctx).Model(&model.SystemConfig{}).
		Where("key = ?", model.ConfigKeyPagesMaxHistoryCount).
		Update("value", "2").Error)
	require.NoError(t, settings.InvalidateSystemConfigCache(ctx, model.ConfigKeyPagesMaxHistoryCount))

	project, err := CreateProject(ctx, Input{
		Name:    "History Site",
		Slug:    "history-site",
		Enabled: true,
	})
	require.NoError(t, err)

	var ids []uint
	for i := 0; i < 3; i++ {
		deployment, uploadErr := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "site.zip", testPagesZip(t, map[string]string{
			"index.html": fmt.Sprintf("v%d", i),
		})), "root")
		require.NoError(t, uploadErr)
		ids = append(ids, deployment.ID)
	}
	// After 3 uploads with keep=2 and no active: only 2 newest remain.
	deployments, err := store.ListPagesDeployments(ctx, project.ID)
	require.NoError(t, err)
	require.Len(t, deployments, 2)
	assert.Equal(t, ids[2], deployments[0].ID)
	assert.Equal(t, ids[1], deployments[1].ID)

	// Activate the older of the remaining two, then upload again.
	_, err = ActivateDeployment(ctx, project.ID, ids[1])
	require.NoError(t, err)

	latest, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "site.zip", testPagesZip(t, map[string]string{
		"index.html": "v-latest",
	})), "root")
	require.NoError(t, err)

	deployments, err = store.ListPagesDeployments(ctx, project.ID)
	require.NoError(t, err)
	require.Len(t, deployments, 2, "must be at most N=2, not active+N newest")

	storedProject, err := store.GetPagesProjectByID(ctx, project.ID)
	require.NoError(t, err)
	require.NotNil(t, storedProject.ActiveDeploymentID)
	assert.Equal(t, ids[1], *storedProject.ActiveDeploymentID)

	kept := map[uint]struct{}{}
	for _, item := range deployments {
		kept[item.ID] = struct{}{}
	}
	_, hasActive := kept[ids[1]]
	_, hasLatest := kept[latest.ID]
	assert.True(t, hasActive, "active deployment must be retained")
	assert.True(t, hasLatest, "newest deployment must fill remaining slot")
}

func TestHistoryCountOnePreservesFreshCandidateUntilActivation(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	require.NoError(t, db.DB(ctx).Model(&model.SystemConfig{}).
		Where("key = ?", model.ConfigKeyPagesMaxHistoryCount).
		Update("value", "1").Error)
	require.NoError(t, settings.InvalidateSystemConfigCache(ctx, model.ConfigKeyPagesMaxHistoryCount))

	project, err := CreateProject(ctx, Input{Name: "Single History", Slug: "single-history", Enabled: true})
	require.NoError(t, err)
	active, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "v1.zip", testPagesZip(t, map[string]string{
		"index.html": "v1",
	})), "user:1")
	require.NoError(t, err)
	_, err = ActivateDeployment(ctx, project.ID, active.ID)
	require.NoError(t, err)

	oldCandidate, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "v2.zip", testPagesZip(t, map[string]string{
		"index.html": "v2",
	})), "user:1")
	require.NoError(t, err)
	deployments, err := store.ListPagesDeployments(ctx, project.ID)
	require.NoError(t, err)
	require.Len(t, deployments, 2)

	newCandidate, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "v3.zip", testPagesZip(t, map[string]string{
		"index.html": "v3",
	})), "user:1")
	require.NoError(t, err)
	deployments, err = store.ListPagesDeployments(ctx, project.ID)
	require.NoError(t, err)
	require.Len(t, deployments, 2)
	kept := map[uint]bool{}
	for _, deployment := range deployments {
		kept[deployment.ID] = true
	}
	assert.True(t, kept[active.ID])
	assert.True(t, kept[newCandidate.ID])
	assert.False(t, kept[oldCandidate.ID])
	var removedUpload model.Upload
	require.NoError(t, db.DB(ctx).First(&removedUpload, oldCandidate.UploadID).Error)
	assert.Equal(t, model.UploadStatusDeleted, removedUpload.Status)

	_, err = ActivateDeployment(ctx, project.ID, newCandidate.ID)
	require.NoError(t, err)
	deployments, err = store.ListPagesDeployments(ctx, project.ID)
	require.NoError(t, err)
	require.Len(t, deployments, 1)
	assert.Equal(t, newCandidate.ID, deployments[0].ID)
}

func TestPruneUsesLockTimeNewestCandidateInsteadOfStaleCaller(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	project, err := CreateProject(ctx, Input{Name: "Concurrent Candidate", Slug: "concurrent-candidate", Enabled: true})
	require.NoError(t, err)
	active, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "v1.zip", testPagesZip(t, map[string]string{
		"index.html": "v1",
	})), "user:1")
	require.NoError(t, err)
	_, err = ActivateDeployment(ctx, project.ID, active.ID)
	require.NoError(t, err)
	staleCandidate, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "v2.zip", testPagesZip(t, map[string]string{
		"index.html": "v2",
	})), "user:1")
	require.NoError(t, err)
	newCandidate, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "v3.zip", testPagesZip(t, map[string]string{
		"index.html": "v3",
	})), "user:1")
	require.NoError(t, err)

	deleted, err := pruneProjectDeploymentHistoryOnce(ctx, project.ID, 1, staleCandidate.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	deployments, err := store.ListPagesDeployments(ctx, project.ID)
	require.NoError(t, err)
	require.Len(t, deployments, 2)
	kept := map[uint]bool{}
	for _, deployment := range deployments {
		kept[deployment.ID] = true
	}
	assert.True(t, kept[active.ID])
	assert.True(t, kept[newCandidate.ID])
	assert.False(t, kept[staleCandidate.ID])
}

func TestDeleteDeploymentAndProjectSoftDeleteUnreferencedArtifacts(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	_, disableStorage := setupPagesStorageMock(t)
	defer disableStorage()
	ctx := context.Background()

	project, err := CreateProject(ctx, Input{Name: "Delete Artifacts", Slug: "delete-artifacts", Enabled: true})
	require.NoError(t, err)
	first, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "first.zip", testPagesZip(t, map[string]string{
		"index.html": "first",
	})), "user:1")
	require.NoError(t, err)
	second, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "second.zip", testPagesZip(t, map[string]string{
		"index.html": "second",
	})), "user:1")
	require.NoError(t, err)

	require.NoError(t, DeleteDeployment(ctx, project.ID, second.ID))
	var secondUpload model.Upload
	require.NoError(t, db.DB(ctx).First(&secondUpload, second.UploadID).Error)
	assert.Equal(t, model.UploadStatusDeleted, secondUpload.Status)

	require.NoError(t, DeleteProject(ctx, project.ID, site.CountRoutesByPagesProject))
	var firstUpload model.Upload
	require.NoError(t, db.DB(ctx).First(&firstUpload, first.UploadID).Error)
	assert.Equal(t, model.UploadStatusDeleted, firstUpload.Status)
	_, err = store.GetPagesProjectByID(ctx, project.ID)
	assert.Error(t, err)
}

func testPagesTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()

	var buffer bytes.Buffer
	gzWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzWriter)
	for name, content := range files {
		require.NoError(t, tarWriter.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(content)),
		}))
		_, err := tarWriter.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, tarWriter.Close())
	require.NoError(t, gzWriter.Close())
	return buffer.Bytes()
}

func testPagesMultipartFile(t *testing.T, fileName string, content []byte) *multipart.FileHeader {
	t.Helper()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("package", fileName)
	require.NoError(t, err)
	_, err = part.Write(content)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest("POST", "/", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	require.NoError(t, req.ParseMultipartForm(int64(len(content))+1024))

	file, header, err := req.FormFile("package")
	require.NoError(t, err)
	file.Close()
	return header
}

func TestOFPDReleaseRetentionAndIndependentClaims(t *testing.T) {
	t.Cleanup(setupPagesTestDB(t))
	ctx := t.Context()
	conn := db.DB(ctx)
	project := store.PagesProject{Name: "Delivery", Slug: "delivery", Enabled: true}
	require.NoError(t, conn.Create(&project).Error)
	previous := store.PagesDeployment{ProjectID: project.ID, DeploymentNumber: 1, UploadID: 301, OFPDUploadID: 401}
	next := store.PagesDeployment{ProjectID: project.ID, DeploymentNumber: 2, UploadID: 302}
	backfill := store.PagesDeployment{ProjectID: project.ID, DeploymentNumber: 3, UploadID: 303}
	for _, release := range []*store.PagesDeployment{&previous, &next, &backfill} {
		require.NoError(t, conn.Create(release).Error)
	}
	now := time.Now().UTC()
	expires := now.Add(ofpdBuildLease)
	require.NoError(t, db.WithinTx(ctx, func(txCtx context.Context) error {
		return store.SwitchPagesDeploymentTx(txCtx, &project, &previous, now, now.Add(ofpdRetiredReadWindow))
	}))
	historical, err := store.ClaimPagesOFPD(ctx, 0, now, expires, "backfill")
	require.NoError(t, err)
	require.Equal(t, next.ID, historical.ID)
	require.NoError(t, db.WithinTx(ctx, func(txCtx context.Context) error {
		return store.SwitchPagesDeploymentTx(txCtx, &project, &backfill, now, now.Add(ofpdRetiredReadWindow))
	}))
	online, err := store.ClaimPagesOFPD(ctx, backfill.ID, now, expires, "online")
	require.NoError(t, err)
	require.Equal(t, backfill.ID, online.ID)
	duplicate, err := store.ClaimPagesOFPD(ctx, backfill.ID, now, expires, "duplicate")
	require.NoError(t, err)
	require.Nil(t, duplicate)
	renewed, err := store.RenewPagesOFPDClaim(ctx, backfill.ID, "online", now.Add(time.Minute), expires.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, renewed)
	attached, err := store.AttachPagesOFPD(ctx, online, 402, "online", now, now.Add(ofpdRetiredReadWindow))
	require.NoError(t, err)
	require.True(t, attached)
	view, err := GetProject(ctx, project.ID)
	require.NoError(t, err)
	require.Equal(t, &backfill.ID, view.OFPDDeploymentID)
	require.ErrorContains(t, DeleteDeployment(ctx, project.ID, previous.ID), errPagesDeleteRetainedDeploy)
	require.NoError(t, conn.Model(&previous).Update("ofpd_retain_until", now.Add(-time.Second)).Error)
	require.NoError(t, DeleteDeployment(ctx, project.ID, previous.ID))
}

func readTestActiveSnapshot(ctx context.Context) (string, error) {
	var version fixtures.ConfigVersion
	err := db.DB(ctx).Where("is_active = ? AND engine = ?", true, "pingora").First(&version).Error
	if err != nil {
		return "", err
	}
	return version.SnapshotJSON, nil
}

func TestPagesProjectDeletionRequiresRemovingSiteReference(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		project := store.PagesProject{Name: "Pages", Slug: "pages"}
		require.NoError(t, store.CreatePagesProjectRecord(ctx, &project))
		deployment := store.PagesDeployment{
			ProjectID: project.ID, DeploymentNumber: 1, Checksum: "archive", Status: store.PagesDeploymentStatusActive,
		}
		_, err := store.CreateDeployment(ctx, &deployment, false)
		require.NoError(t, err)
		require.NoError(t, store.UpdateProject(ctx, &project, map[string]any{"active_deployment_id": deployment.ID}))
		require.NoError(t, db.WithinTx(ctx, func(txCtx context.Context) error {
			if err := LockRouteBinding(txCtx, project.ID, true); err != nil {
				return err
			}
			return db.DB(txCtx).Create(&fixtures.ProxyRoute{
				SiteName: "pages.example", UpstreamType: "pages", PagesProjectID: &project.ID,
			}).Error
		}))

		err = DeleteProject(ctx, project.ID, site.CountRoutesByPagesProject)
		require.EqualError(t, err, errPagesDeleteReferenced)
		require.NoError(t, conn.Where("pages_project_id = ?", project.ID).Delete(&fixtures.ProxyRoute{}).Error)
		require.NoError(t, DeleteProject(ctx, project.ID, site.CountRoutesByPagesProject))
		require.ErrorIs(t, ValidateRouteBinding(ctx, project.ID), gorm.ErrRecordNotFound)
	})
}
