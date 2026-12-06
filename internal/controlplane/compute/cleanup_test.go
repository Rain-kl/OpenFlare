// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	"context"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCleanupComputePackagesRetainsServingAndStagedVersions(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		now := time.Now().UTC()
		old := now.Add(-2 * time.Minute)
		project := fixtures.ComputeProject{Name: "application", OwnerUserID: 21}
		require.NoError(t, conn.Create(&project).Error)
		newVersion := func(id uint64, key string, targeted *time.Time) fixtures.ComputeDeployment {
			t.Helper()
			rec := model.Upload{
				ID: id, UserID: project.OwnerUserID, FilePath: key,
				Status: model.UploadStatusUsed, Type: upload.ReservedComputeDeploymentType, FileSize: 10,
			}
			require.NoError(t, conn.Create(&rec).Error)
			deployment := fixtures.ComputeDeployment{ProjectID: project.ID, UploadID: id, LastTargetedAt: targeted}
			require.NoError(t, conn.Create(&deployment).Error)
			return deployment
		}
		retired := newVersion(1, "compute/old", &old)
		serving := newVersion(2, "compute/serving", &old)
		desired := newVersion(3, "compute/target", &old)
		unused := newVersion(4, "compute/new", nil)
		shared := newVersion(5, "compute/shared", &old)
		grace := newVersion(6, "compute/recent", &now)
		require.NoError(t, conn.Create(&fixtures.ComputeTarget{ProjectID: project.ID, DeploymentID: desired.ID, Revision: 2}).Error)
		ready := now.Add(20 * time.Second)
		require.NoError(t, conn.Create(&fixtures.ComputePreparation{DeploymentID: serving.ID, ExecutorNodeID: 20, Serving: true, ReadyUntil: &ready}).Error)
		require.NoError(t, conn.Create(&model.Upload{ID: 7, UserID: 33, FilePath: "compute/shared", Status: model.UploadStatusUsed, Type: "generic"}).Error)

		var deleted []string
		t.Cleanup(objectstore.MockStorage(nil, nil, func(_ context.Context, key string) error {
			deleted = append(deleted, key)
			return nil
		}))
		previous := objectstore.IsEnabledFunc
		objectstore.IsEnabledFunc = func() bool { return true }
		objectstore.ResetCache()
		t.Cleanup(func() {
			objectstore.IsEnabledFunc = previous
			objectstore.ResetCache()
		})

		upload.RegisterRetiredPackageCleaner("compute", CleanupObsoletePackages)
		t.Cleanup(func() { upload.RegisterRetiredPackageCleaner("compute", nil) })

		_, err := (&upload.SystemCleanupHandler{}).Execute(ctx, nil)
		require.NoError(t, err)
		_, err = (&upload.SystemCleanupHandler{}).Execute(ctx, nil)
		require.NoError(t, err)

		require.Equal(t, []string{"compute/old"}, deleted)
		for _, deployment := range []fixtures.ComputeDeployment{retired, shared} {
			var stored fixtures.ComputeDeployment
			require.NoError(t, conn.First(&stored, deployment.ID).Error)
			require.Zero(t, stored.UploadID)
		}
		for _, deployment := range []fixtures.ComputeDeployment{serving, desired, unused, grace} {
			var stored fixtures.ComputeDeployment
			require.NoError(t, conn.First(&stored, deployment.ID).Error)
			require.Equal(t, deployment.UploadID, stored.UploadID)
		}

		// Non-zero upload_id values remain uniquely constrained while multiple retired upload_id = 0 rows coexist.
		dupErr := conn.Create(&fixtures.ComputeDeployment{
			ProjectID: project.ID, UploadID: desired.UploadID, Runtime: "wasi-http",
		}).Error
		require.Error(t, dupErr)
	})
}
