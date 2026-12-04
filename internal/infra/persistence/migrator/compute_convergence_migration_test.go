// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package migrator

import (
	"context"
	"fmt"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/glebarez/sqlite"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestComputeReleaseConvergenceMigrations(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		testComputeConvergenceForDialect(t, func(t *testing.T, name string) gorm.Dialector {
			return sqlite.Open(filepath.Join(t.TempDir(), name+".db"))
		}, dialectSqlite, "goose/sqlite")
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := strings.TrimSpace(os.Getenv("OPENFLARE_TEST_POSTGRES_DSN"))
		if dsn == "" {
			t.Skip("OPENFLARE_TEST_POSTGRES_DSN is not set")
		}
		testComputeConvergenceForDialect(t, func(t *testing.T, _ string) gorm.Dialector {
			return postgres.Open(dsn)
		}, dialectPostgres, "goose/postgres")
	})
}

func testComputeConvergenceForDialect(
	t *testing.T,
	openDialector func(*testing.T, string) gorm.Dialector,
	dialect, directory string,
) {
	t.Helper()
	openIsolatedDB := func(t *testing.T, name string) *gorm.DB {
		t.Helper()
		conn, err := gorm.Open(openDialector(t, name), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := conn.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
		if dialect == dialectPostgres {
			schema := fmt.Sprintf("compute_conv_%s_%d", name, time.Now().UnixNano())
			require.NoError(t, conn.Exec("CREATE SCHEMA "+schema).Error)
			t.Cleanup(func() { require.NoError(t, conn.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
			require.NoError(t, conn.Exec("SET search_path TO "+schema).Error)
		}
		return conn
	}

	t.Run("empty install", func(t *testing.T) {
		conn := openIsolatedDB(t, "empty")
		report, err := runRelationalMigrations(conn, dialect, dialect, directory)
		require.NoError(t, err)
		require.True(t, report.Applied)
		require.True(t, conn.Migrator().HasTable(&fixtures.ComputeTarget{}))
		require.True(t, conn.Migrator().HasTable(&fixtures.ComputeTargetNode{}))
		require.False(t, conn.Migrator().HasColumn(&fixtures.ComputeProject{}, "active_deployment_id"))
		require.False(t, conn.Migrator().HasColumn(&fixtures.ComputeDeployment{}, "executor_node_id"))
		require.False(t, conn.Migrator().HasColumn(&fixtures.ComputePreparation{}, "reserved_until"))
	})

	t.Run("adopts a515cf63 active package and replica", func(t *testing.T) {
		conn := openIsolatedDB(t, "adopt")
		sqlDB, err := conn.DB()
		require.NoError(t, err)
		goose.SetBaseFS(migrationFS)
		require.NoError(t, goose.SetDialect(dialect))
		require.NoError(t, goose.UpTo(sqlDB, directory, 202612020001))

		now := time.Now().UTC()
		readyUntil := now.Add(time.Minute)
		var owner model.User
		require.NoError(t, conn.Where("username = ?", "admin").Take(&owner).Error)

		require.NoError(t, conn.Exec(`INSERT INTO w_uploads
			(id, user_id, file_name, file_path, file_size, mime_type, extension, hash, status, type, created_at, updated_at)
			VALUES (101, ?, 'fn.zip', 'compute/fn.zip', 64, 'application/zip', 'zip', ?, 'used', 'openflare_compute_deployment', ?, ?)`,
			owner.ID, strings.Repeat("a", 64), now, now).Error)
		require.NoError(t, conn.Exec(`INSERT INTO w_uploads
			(id, user_id, file_name, file_path, file_size, mime_type, extension, hash, status, type, created_at, updated_at)
			VALUES (102, ?, 'fn2.zip', 'compute/fn2.zip', 64, 'application/zip', 'zip', ?, 'used', 'openflare_compute_deployment', ?, ?)`,
			owner.ID, strings.Repeat("b", 64), now, now).Error)

		require.NoError(t, conn.Exec(`INSERT INTO of_nodes
			(id, node_id, name, access_token, status, node_type, engine, capabilities_json, compute_direct_url, last_seen_at, created_at, updated_at)
			VALUES
				(11, 'legacy-exec', 'Legacy Exec', 'exec-token', 'online', 'compute_node', 'pingora', ?, 'https://exec.example.test:8443', ?, ?, ?),
				(12, 'legacy-edge', 'Legacy Edge', 'edge-token', 'online', 'edge_node', 'pingora', '[]', '', ?, ?, ?)`,
			fmt.Sprintf("[%q,%q]", protocol.ComputeExecutorCapability, "compute_direct_v1"),
			now, now, now, now, now, now).Error)

		require.NoError(t, conn.Exec(`INSERT INTO of_compute_projects
			(id, name, pending_deployment_id, active_deployment_id, intent_revision, release_sequence, created_at, updated_at)
			VALUES (21, 'legacy-app', 32, 31, 3, 2, ?, ?)`, now, now).Error)
		require.NoError(t, conn.Exec(`INSERT INTO of_compute_deployments
			(id, project_id, executor_node_id, placement, upload_id, runtime, package_sha256, package_size, source, source_ref, created_at)
			VALUES
				(31, 21, 11, '{"node_type":"compute_node","network_group":"legacy"}', 101, 'wasi-http', ?, 64, 'upload', 'fn.zip', ?),
				(32, 21, 11, NULL, 102, 'wasi-http', ?, 64, 'upload', 'fn2.zip', ?)`,
			strings.Repeat("a", 64), now, strings.Repeat("b", 64), now).Error)
		require.NoError(t, conn.Exec(`INSERT INTO of_compute_replicas
			(deployment_id, executor_node_id, revision, attempt, report_sequence, ready_until, reserved_until)
			VALUES
				(31, 11, 2, 4, 9, ?, NULL),
				(32, 11, 3, 0, 0, NULL, ?)`, readyUntil, readyUntil).Error)
		require.NoError(t, conn.Exec(`INSERT INTO of_proxy_routes
			(site_name, origin_url, enabled, upstream_type, compute_project_id, created_at, updated_at)
			VALUES ('legacy.example', '', true, 'compute', 21, ?, ?)`, now, now).Error)

		require.NoError(t, conn.Exec(`INSERT INTO of_compute_relay_attachments
			(compute_node_id, relay_id, service_name, session_token, lease_expires_at, created_at, updated_at)
			VALUES (11, 2147483660, 'edge-session', 'edge-session-token', ?, ?, ?), (11, 1, 'relay-session', 'obsolete-token', ?, ?, ?)`, readyUntil, now, now, readyUntil, now, now).Error)

		report, err := runRelationalMigrations(conn, dialect, dialect, directory)
		require.NoError(t, err)
		require.True(t, report.Applied)

		require.False(t, conn.Migrator().HasTable("of_compute_relay_attachments"))
		var sessions []fixtures.ComputeEdgeAttachment
		require.NoError(t, conn.Find(&sessions).Error)
		require.Len(t, sessions, 1)
		require.EqualValues(t, 12, sessions[0].EdgeNodeID)
		require.Equal(t, "edge-session", sessions[0].ServiceName)

		prevDB := db.DB(context.Background())
		db.SetDB(conn)
		t.Cleanup(func() { db.SetDB(prevDB) })

		project, err := cpcompute.GetProject(context.Background(), 21)
		require.NoError(t, err)
		require.EqualValues(t, owner.ID, project.OwnerUserID)
		require.Len(t, project.Targets, 1)
		require.EqualValues(t, 0, project.Targets[0].RegionID)
		require.EqualValues(t, 31, project.Targets[0].DeploymentID)
		require.EqualValues(t, 3, project.Targets[0].Revision)

		var replica fixtures.ComputePreparation
		require.NoError(t, conn.Where("deployment_id = 31 AND executor_node_id = 11").Take(&replica).Error)
		require.EqualValues(t, 0, replica.RegionID)
		require.True(t, replica.Serving)
		require.EqualValues(t, 2, replica.Revision)
		require.EqualValues(t, 4, replica.Attempt)

		var pendingCount int64
		require.NoError(t, conn.Model(&fixtures.ComputePreparation{}).Where("deployment_id = 32").Count(&pendingCount).Error)
		require.Zero(t, pendingCount)

		// Verify both rolling and legacy Edge routing read the adopted active deployment.
		rollingSnap, err := cpcompute.ListRoutingSnapshot(context.Background(), owner.ID, now, true)
		require.NoError(t, err)
		require.Len(t, rollingSnap.Targets, 1)
		require.EqualValues(t, 31, rollingSnap.Targets[0].DeploymentID)
		require.Len(t, rollingSnap.Replicas, 1)
		require.EqualValues(t, 11, rollingSnap.Replicas[0].ExecutorNodeID)

		legacySnap, err := cpcompute.ListRoutingSnapshot(context.Background(), owner.ID, now, false)
		require.NoError(t, err)
		require.Len(t, legacySnap.Targets, 1)
		require.EqualValues(t, 31, legacySnap.Targets[0].DeploymentID)
		require.Len(t, legacySnap.Replicas, 1)
		require.EqualValues(t, 11, legacySnap.Replicas[0].ExecutorNodeID)

		edgeCtx := cpnode.EdgeRoutingContext{ID: 12, NodeID: "legacy-edge", OwnerUserID: owner.ID}
		rollingReleases, _, _, err := publication.BuildRollingComputeRouting(context.Background(), edgeCtx)
		require.NoError(t, err)
		require.Len(t, rollingReleases, 1)
		require.EqualValues(t, 31, rollingReleases[0].DeploymentID)

		legacyReleases, _, _, err := publication.BuildComputeRouting(context.Background(), edgeCtx)
		require.NoError(t, err)
		require.Len(t, legacyReleases, 1)
		require.EqualValues(t, 31, legacyReleases[0].DeploymentID)
	})

	t.Run("blocks ambiguous owner active project instead of dropping", func(t *testing.T) {
		conn := openIsolatedDB(t, "ambiguous")
		sqlDB, err := conn.DB()
		require.NoError(t, err)
		goose.SetBaseFS(migrationFS)
		require.NoError(t, goose.SetDialect(dialect))
		require.NoError(t, goose.UpTo(sqlDB, directory, 202612020001))

		now := time.Now().UTC()
		other := model.User{ID: 901, Username: "second-admin", Password: "hash", IsAdmin: true, IsActive: true, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, conn.Create(&other).Error)
		require.NoError(t, conn.Exec(`INSERT INTO of_nodes
			(id, node_id, name, access_token, status, node_type, engine, created_at, updated_at)
			VALUES (11, 'ambiguous-exec', 'Executor', 'exec-token', 'online', 'compute_node', 'pingora', ?, ?)`, now, now).Error)
		require.NoError(t, conn.Exec(`INSERT INTO of_compute_projects
			(id, name, active_deployment_id, intent_revision, release_sequence, created_at, updated_at)
			VALUES (51, 'ambiguous-app', 61, 1, 1, ?, ?)`, now, now).Error)
		require.NoError(t, conn.Exec(`INSERT INTO of_compute_deployments
			(id, project_id, executor_node_id, upload_id, runtime, package_sha256, package_size, source, source_ref, created_at)
			VALUES (61, 51, 1, 201, 'wasi-http', ?, 64, 'upload', 'fn.zip', ?)`,
			strings.Repeat("c", 64), now).Error)

		require.NoError(t, conn.Exec(`INSERT INTO of_compute_replicas
			(deployment_id, executor_node_id, revision, attempt, report_sequence, ready_until)
			VALUES (61, 11, 1, 1, 1, ?)`, now.Add(time.Minute)).Error)

		_, err = runRelationalMigrations(conn, dialect, dialect, directory)
		require.ErrorContains(t, err, "202612020012_adopt_compute_regional_targets.sql")
		var legacyReplicas int64
		require.NoError(t, conn.Table("of_compute_replicas").Where("deployment_id = ? AND region_id IS NULL", 61).Count(&legacyReplicas).Error)
		require.EqualValues(t, 1, legacyReplicas)
		require.True(t, conn.Migrator().HasColumn(&fixtures.ComputeProject{}, "active_deployment_id"))

		require.NoError(t, conn.Exec("UPDATE of_compute_projects SET owner_user_id = ? WHERE id = 51", other.ID).Error)
		require.NoError(t, conn.Exec("UPDATE of_nodes SET owner_user_id = ? WHERE id = 11", other.ID).Error)
		_, err = runRelationalMigrations(conn, dialect, dialect, directory)
		require.NoError(t, err)
		var project fixtures.ComputeProject
		require.NoError(t, conn.First(&project, 51).Error)
		require.False(t, project.Stopped)
		require.Zero(t, project.RuntimeGeneration)
		var target fixtures.ComputeTarget
		require.NoError(t, conn.Where("project_id = ? AND region_id = ?", 51, 0).Take(&target).Error)
		require.EqualValues(t, 61, target.DeploymentID)
		var replica fixtures.ComputePreparation
		require.NoError(t, conn.Where("deployment_id = ? AND executor_node_id = ?", 61, 11).Take(&replica).Error)
		require.True(t, replica.Serving)
	})
}
