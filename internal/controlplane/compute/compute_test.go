// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	"context"
	"fmt"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"testing"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestComputeDomainLifecycleAndFencingDualDB(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		ownerID := uint64(42)

		project, err := CreateProject(ctx, ownerID, "dual-db-app")
		require.NoError(t, err)

		execNode := fixtures.OpenFlareNode{
			NodeID:           "compute-dual",
			Name:             "Compute Dual",
			OwnerUserID:      ownerID,
			NodeType:         cpnode.ComputeNodeType,
			Engine:           cpnode.EnginePingora,
			AccessToken:      "compute-dual-token",
			CapabilitiesJSON: fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability),
		}
		require.NoError(t, conn.Create(&execNode).Error)

		otherExec := fixtures.OpenFlareNode{
			NodeID:           "compute-other",
			Name:             "Compute Other",
			OwnerUserID:      99,
			NodeType:         cpnode.ComputeNodeType,
			Engine:           cpnode.EnginePingora,
			AccessToken:      "compute-other-token",
			CapabilitiesJSON: fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability),
		}
		require.NoError(t, conn.Create(&otherExec).Error)

		dep := fixtures.ComputeDeployment{
			ProjectID:     project.ID,
			UploadID:      1001,
			Runtime:       "wasi-http",
			PackageSHA256: "deadbeef",
			PackageSize:   42,
			Source:        "upload",
		}
		require.NoError(t, conn.Create(&dep).Error)

		// Wrong owner executor node must fail with ErrInvalidTargetNodes.
		_, err = DeployTarget(ctx, ownerID, project.ID, DeployTargetInput{
			DeploymentID:    dep.ID,
			RegionID:        0,
			IntentRevision:  0,
			ExecutorNodeIDs: &[]uint{otherExec.ID},
		})
		require.ErrorIs(t, err, ErrInvalidTargetNodes)

		// Stale intent revision returns ErrIntentChanged.
		_, err = DeployTarget(ctx, ownerID, project.ID, DeployTargetInput{
			DeploymentID:    dep.ID,
			RegionID:        0,
			IntentRevision:  99,
			ExecutorNodeIDs: &[]uint{execNode.ID},
		})
		require.ErrorIs(t, err, ErrIntentChanged)

		deployed, err := DeployTarget(ctx, ownerID, project.ID, DeployTargetInput{
			DeploymentID:    dep.ID,
			RegionID:        0,
			IntentRevision:  0,
			ExecutorNodeIDs: &[]uint{execNode.ID},
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, deployed.IntentRevision)

		execCtx := ExecutorContext{
			ID:                 execNode.ID,
			NodeID:             execNode.NodeID,
			OwnerUserID:        ownerID,
			NodeType:           execNode.NodeType,
			Engine:             execNode.Engine,
			AccessToken:        execNode.AccessToken,
			HasComputeExecutor: true,
		}
		require.NoError(t, ReconcileNodeTargets(ctx, execCtx))

		assignments, err := ListAssignments(ctx, execCtx)
		require.NoError(t, err)
		require.Len(t, assignments, 1)

		attempt, err := ClaimPreparation(ctx, execCtx, project.ID, dep.ID, deployed.IntentRevision, 0)
		require.NoError(t, err)
		require.EqualValues(t, 1, attempt)

		_, err = ClaimPreparation(ctx, execCtx, project.ID, dep.ID, deployed.IntentRevision, 0)
		require.ErrorIs(t, err, ErrAttemptChanged)

		err = ReportReadiness(ctx, execCtx, project.ID, dep.ID, deployed.IntentRevision, attempt, 2, true)
		require.NoError(t, err)

		err = ReportReadiness(ctx, execCtx, project.ID, dep.ID, deployed.IntentRevision, attempt, 1, true)
		require.ErrorIs(t, err, ErrReportSuperseded)

		// DeleteProjectWithRefCheck blocks when bound and succeeds once unbound.
		err = DeleteProjectWithRefCheck(ctx, ownerID, project.ID, func(context.Context, uint) (int64, error) {
			return 1, nil
		})
		require.ErrorIs(t, err, ErrProjectInUse)

		// Clean target and remove upload reference via DeleteProjectWithRefCheck after simulating upload table absent/ignored?
		// Note: project has UploadID=1001 not created in w_uploads here, so clear uploads or create w_uploads record first.
		require.NoError(t, conn.Create(&model.Upload{
			ID:       1001,
			UserID:   ownerID,
			Type:     "openflare_compute_deployment",
			Status:   model.UploadStatusUsed,
			Hash:     "deadbeef",
			FileSize: 42,
			FileName: "fn.zip",
		}).Error)
		now := time.Now().UTC()
		require.NoError(t, conn.Model(&model.Upload{}).Where("id = 1001").Update("updated_at", now).Error)

		require.NoError(t, DeleteProjectWithRefCheck(ctx, ownerID, project.ID, func(context.Context, uint) (int64, error) {
			return 0, nil
		}))
		_, err = GetProject(ctx, project.ID)
		require.ErrorIs(t, err, ErrNotFound)
	})
}
