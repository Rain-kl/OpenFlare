// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pages

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages/internal/store"

	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	infrasettings "github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/ofpd"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetProjectLatestPackageMetadataPreservesZeroTotalSize(t *testing.T) {
	cleanup := setupPagesTestDB(t)
	defer cleanup()
	ctx := context.Background()
	settings, err := json.Marshal(objectstore.Config{
		Driver: objectstore.DriverLocal,
		Local:  objectstore.LocalConfig{Root: t.TempDir()},
	})
	require.NoError(t, err)
	require.NoError(t, infrasettings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyStorageConfig, string(settings)))
	objectstore.ResetCache()
	t.Cleanup(func() {
		require.NoError(t, infrasettings.InvalidateSystemConfigCache(ctx, model.ConfigKeyStorageConfig))
		objectstore.ResetCache()
	})

	project, err := CreateProject(ctx, Input{
		OwnerUserID: 101,
		Name:        "Empty Files",
		Slug:        "empty-files",
		Enabled:     true,
		EntryFile:   "index.html",
	})
	if err != nil {
		t.Fatalf("CreateProject() error = %v", err)
	}
	packageBytes := testPagesZip(t, map[string]string{
		"index.html": "",
		".gitkeep":   "",
	})
	deployment, err := UploadDeployment(
		ctx,
		project.ID,
		testPagesMultipartFile(t, "empty-files.zip", packageBytes),
		"test",
	)
	if err != nil {
		t.Fatalf("UploadDeployment() error = %v", err)
	}
	if _, err := ActivateDeployment(ctx, project.ID, deployment.ID); err != nil {
		t.Fatalf("ActivateDeployment() error = %v", err)
	}
	if err := db.DB(ctx).Create(&fixtures.ConfigVersion{
		Version: "v-package-metadata",
		SnapshotJSON: fmt.Sprintf(
			`{"routes":[{"upstream_type":"pages","pages_project_id":%d}]}`,
			project.ID,
		),
		SupportFilesJSON: "[]",
		Checksum:         "package-metadata-config",
		IsActive:         true,
		CreatedBy:        "test",
	}).Error; err != nil {
		t.Fatalf("create active ConfigVersion error = %v", err)
	}

	got, err := GetProjectLatestPackageMetadata(ctx, readTestActiveSnapshot, project.ID)
	if err != nil {
		t.Fatalf("GetProjectLatestPackageMetadata(%d) error = %v", project.ID, err)
	}
	wantHashBytes := sha256.Sum256(packageBytes)
	wantHash := hex.EncodeToString(wantHashBytes[:])
	if got.DeploymentID != deployment.ID || got.Hash != wantHash {
		t.Errorf("GetProjectLatestPackageMetadata(%d) identity = (%d, %q), want (%d, %q)",
			project.ID, got.DeploymentID, got.Hash, deployment.ID, wantHash)
	}
	if got.PackageSize != int64(len(packageBytes)) {
		t.Errorf("GetProjectLatestPackageMetadata(%d).PackageSize = %d, want %d",
			project.ID, got.PackageSize, len(packageBytes))
	}
	if got.FileCount != 2 || got.TotalSize != 0 {
		t.Errorf("GetProjectLatestPackageMetadata(%d) content = (%d files, %d bytes), want (2 files, 0 bytes)",
			project.ID, got.FileCount, got.TotalSize)
	}
	_, err = (&ofpdBackfillHandler{}).Execute(ctx, nil)
	require.NoError(t, err)
	origin, err := GetProjectLatestPackageMetadata(ctx, readTestActiveSnapshot, project.ID)
	require.NoError(t, err)
	require.NotNil(t, origin.OFPD)
	require.Equal(t, ofpd.Version, origin.OFPD.Version)
	ofpdETag := strconv.Quote(origin.OFPD.Hash)
	catalog, err := DescribePagesDelivery(ctx, 101, "v-package-metadata", []uint{project.ID, project.ID + 1})
	require.NoError(t, err)
	require.Equal(t, "v-package-metadata", catalog.SiteRevision)
	require.Len(t, catalog.Projects, 1)
	require.Equal(t, origin.OFPDRelease, catalog.Projects[0].OFPDRelease)
	require.Zero(t, catalog.Projects[0].TotalSize)
	foreignCatalog, err := DescribePagesDelivery(ctx, 202, "v-package-metadata", []uint{project.ID})
	require.NoError(t, err)
	require.Empty(t, foreignCatalog.Projects)
	allowed, err := store.PagesProjectOwnedBy(ctx, 202, project.ID)
	require.NoError(t, err)
	require.False(t, allowed)
	grant, err := PresignPinnedOFPD(ctx, project.ID, deployment.ID, ofpdETag)
	require.NoError(t, err)
	require.Empty(t, grant.URL, "local storage retains controller range reads")
	require.Greater(t, grant.TTLSec, int64(0))
	rootRange := fmt.Sprintf("bytes=%d-%d", origin.OFPD.RootOffset, origin.OFPD.Size-1)
	verifyOFPD := func() {
		pinned, err := OpenPinnedOFPD(ctx, project.ID, deployment.ID, ofpdETag, rootRange)
		require.NoError(t, err)
		root, err := io.ReadAll(pinned.Body)
		require.NoError(t, err)
		require.NoError(t, pinned.Body.Close())
		digest := sha256.Sum256(root)
		require.Equal(t, origin.OFPD.RootDigest, hex.EncodeToString(digest[:]))
	}
	verifyOFPD()

	etag := strconv.Quote(got.Hash)
	span, err := OpenPinnedProjectPackage(ctx, readTestActiveSnapshot, project.ID, etag, "bytes=4-11")
	require.NoError(t, err)
	partial, err := io.ReadAll(span.Body)
	require.NoError(t, err)
	require.NoError(t, span.Body.Close())
	require.Equal(t, packageBytes[4:12], partial)
	require.Equal(t, int64(8), span.ContentLength)
	require.Equal(t, fmt.Sprintf("bytes 4-11/%d", len(packageBytes)), span.ContentRange)
	require.Equal(t, etag, span.ETag)

	invalid, err := OpenPinnedProjectPackage(ctx, readTestActiveSnapshot, project.ID, etag, "bytes=0-3,8-11")
	require.ErrorIs(t, err, ErrPackageRangeInvalid)
	require.Equal(t, fmt.Sprintf("bytes */%d", len(packageBytes)), invalid.ContentRange)

	next, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "next.zip", testPagesZip(t, map[string]string{
		"index.html": "new version",
	})), "test")
	require.NoError(t, err)
	_, err = ActivateDeployment(ctx, project.ID, next.ID)
	require.NoError(t, err)
	_, err = OpenPinnedProjectPackage(ctx, readTestActiveSnapshot, project.ID, etag, "bytes=4-11")
	require.ErrorIs(t, err, ErrPackageVersionMismatch)
	current, err := GetProjectLatestPackageMetadata(ctx, readTestActiveSnapshot, project.ID)
	require.NoError(t, err)
	require.Greater(t, current.ReleaseSequence, origin.ReleaseSequence)
	require.Nil(t, current.OFPD)
	require.Equal(t, origin.OFPDRelease, current.OFPDRelease)

	// A slow conversion can outlive the old retirement timer. Its current
	// serving version remains readable and protected from history pruning.
	require.NoError(t, db.DB(ctx).Model(&store.PagesDeployment{}).Where("id = ?", deployment.ID).
		Update("ofpd_retain_until", time.Now().Add(-time.Minute)).Error)
	_, err = pruneProjectDeploymentHistoryOnce(ctx, project.ID, 1, 0)
	require.NoError(t, err)
	require.Error(t, DeleteDeployment(ctx, project.ID, deployment.ID))
	verifyOFPD()

	_, err = (&ofpdBackfillHandler{}).Execute(ctx, nil)
	require.NoError(t, err)
	current, err = GetProjectLatestPackageMetadata(ctx, readTestActiveSnapshot, project.ID)
	require.NoError(t, err)
	require.Equal(t, next.ID, current.OFPDRelease.DeploymentID)
	require.Equal(t, current.ReleaseSequence, current.OFPDRelease.ReleaseSequence)
	catalog, err = DescribePagesDelivery(ctx, 101, "v-package-metadata", []uint{project.ID})
	require.NoError(t, err)
	require.Len(t, catalog.Retiring, 1)
	require.Equal(t, deployment.ID, catalog.Retiring[0].DeploymentID)
	verifyOFPD()
	require.NoError(t, db.DB(ctx).Model(&store.PagesDeployment{}).Where("id = ?", deployment.ID).
		Update("ofpd_retain_until", time.Now().Add(-time.Minute)).Error)
	_, err = OpenPinnedOFPD(ctx, project.ID, deployment.ID, ofpdETag, rootRange)
	require.ErrorIs(t, err, ErrOFPDUnavailable)

	unownedProject := &store.PagesProject{
		OwnerUserID: 0, Name: "unowned-pages", Slug: "unowned-pages", Enabled: true,
		ActiveDeploymentID: &next.ID,
	}
	require.NoError(t, db.DB(ctx).Create(unownedProject).Error)
	unownedCatalog, err := DescribePagesDelivery(ctx, 0, "v-package-metadata", []uint{unownedProject.ID})
	require.NoError(t, err)
	require.Empty(t, unownedCatalog.Projects)
	require.Empty(t, unownedCatalog.Retiring)
	unownedAllowed, err := store.PagesProjectOwnedBy(ctx, 0, unownedProject.ID)
	require.NoError(t, err)
	require.False(t, unownedAllowed)
}

func TestPagesDeliveryFollowsActivationAndRollbackWithoutRewritingSites(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		_, disableStorage := setupPagesStorageMock(t)
		t.Cleanup(disableStorage)
		ctx := t.Context()
		const owner = 101
		project, err := CreateProject(ctx, Input{
			OwnerUserID: owner, Name: "Live", Slug: "live", Enabled: true,
		})
		require.NoError(t, err)
		upload := func(body string) *DeploymentView {
			t.Helper()
			data := testPagesZip(t, map[string]string{"index.html": body})
			deployment, err := UploadDeployment(ctx, project.ID, testPagesMultipartFile(t, "site.zip", data), "test")
			require.NoError(t, err)
			return deployment
		}
		first, second := upload("first"), upload("second")
		snapshot := fmt.Sprintf(`{"routes":[{"upstream_type":"pages","enabled":true,"pages_deployment":{"project_id":%d,"deployment_id":%d,"checksum":%q},"extra":"keep"}],"waf":{"rule_groups":[]}}`,
			project.ID, first.ID, first.Checksum)
		release := fixtures.ConfigVersion{Version: "sites-1", SnapshotJSON: snapshot, Checksum: "sites", IsActive: true, CreatedBy: "test"}
		require.NoError(t, conn.Create(&release).Error)

		var sequence int64
		for _, target := range []*DeploymentView{first, second, first} {
			_, err := ActivateDeploymentAs(ctx, project.ID, target.ID, "user:101")
			require.NoError(t, err)
			catalog, err := DescribePagesDelivery(ctx, owner, release.Version, []uint{project.ID})
			require.NoError(t, err)
			require.Equal(t, release.Version, catalog.SiteRevision)
			require.Len(t, catalog.Projects, 1)
			item := catalog.Projects[0]
			require.Equal(t, project.ID, item.ProjectID)
			require.Equal(t, target.ID, item.DeploymentID)
			require.Equal(t, target.Checksum, item.Hash)
			require.Greater(t, item.ReleaseSequence, sequence)
			sequence = item.ReleaseSequence

			stored, err := readTestActiveSnapshot(ctx)
			require.NoError(t, err)
			require.Equal(t, snapshot, stored)
		}
		other, err := DescribePagesDelivery(ctx, owner+1, release.Version, []uint{project.ID})
		require.NoError(t, err)
		require.Empty(t, other.Projects)
	})
}
