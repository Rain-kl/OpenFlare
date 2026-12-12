// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package migrator

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestPagesOFPDMigrations(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		testPagesOFPDMigrations(t, sqlite.Open(filepath.Join(t.TempDir(), "ofpd.db")), dialectSqlite, "goose/sqlite")
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := strings.TrimSpace(os.Getenv("OPENFLARE_TEST_POSTGRES_DSN"))
		if dsn == "" {
			t.Skip("OPENFLARE_TEST_POSTGRES_DSN is not set")
		}
		testPagesOFPDMigrations(t, postgres.Open(dsn), dialectPostgres, "goose/postgres")
	})
}

func testPagesOFPDMigrations(t *testing.T, dialector gorm.Dialector, dialect, directory string) {
	t.Helper()
	db, err := gorm.Open(dialector, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	if dialect == dialectPostgres {
		schema := fmt.Sprintf("pages_ofpd_%d", time.Now().UnixNano())
		require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
		t.Cleanup(func() { require.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
		require.NoError(t, db.Exec("SET search_path TO "+schema).Error)
	}
	goose.SetBaseFS(migrationFS)
	require.NoError(t, goose.SetDialect(dialect))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611290002))
	require.True(t, db.Migrator().HasColumn("of_pages_projects", "release_sequence"))
	require.True(t, db.Migrator().HasColumn("of_pages_deployments", "ofpd_upload_id"))
	schedule := model.Schedule{}
	require.NoError(t, db.Where("task_type = ?", "of_pages_ofpd_backfill").First(&schedule).Error)
	require.Equal(t, "* * * * *", schedule.Cron)
	require.True(t, schedule.IsActive)
	require.True(t, schedule.HideSuccessLog)

	require.NoError(t, db.Exec(`INSERT INTO of_pages_projects (id,name,slug,active_deployment_id,release_sequence)
		VALUES (901,'fixture','fixture',902,8)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_pages_deployments
		(id, project_id, deployment_number, checksum, artifact_path, ofpd_upload_id, ofpd_retain_until)
		VALUES (902,901,2,'pending','',0,NULL), (903,901,1,'ready','',10,CURRENT_TIMESTAMP)`).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611290004))
	var project struct {
		OFPDDeploymentID    *uint `gorm:"column:ofpd_deployment_id"`
		OwnerUserID         uint64
		OFPDReleaseSequence int64 `gorm:"column:ofpd_release_sequence"`
	}
	require.NoError(t, db.Table("of_pages_projects").Select("ofpd_deployment_id", "ofpd_release_sequence").Where("id = 901").Take(&project).Error)
	require.NotNil(t, project.OFPDDeploymentID)
	require.EqualValues(t, 903, *project.OFPDDeploymentID)
	require.EqualValues(t, 7, project.OFPDReleaseSequence)

	require.NoError(t, goose.UpTo(sqlDB, directory, 202611290005))
	require.True(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "ofc_peer_port"))
	require.True(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "ofc_peer_certificate"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611290006))
	projectCompute := fixtures.ComputeProject{Name: "fixture"}
	require.NoError(t, db.Select("Name", "IntentRevision", "CreatedAt", "UpdatedAt").Create(&projectCompute).Error)
	now := time.Now().UTC()
	require.NoError(t, db.Exec(`INSERT INTO of_compute_deployments
		(id, project_id, executor_node_id, upload_id, runtime, package_sha256, package_size, source, source_ref, created_at)
		VALUES (1, ?, 1, 10, 'fixture', ?, 123, '', '', ?)`,
		projectCompute.ID, strings.Repeat("a", 64), now).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_compute_replicas
		(deployment_id, executor_node_id, revision, attempt)
		VALUES (1, 1, 1, 2)`).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300001))
	require.True(t, db.Migrator().HasColumn(&fixtures.ProxyRoute{}, "compute_project_id"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300002))
	require.True(t, db.Migrator().HasColumn(&fixtures.Tunnel{}, "compute_call_seed"))
	require.True(t, db.Migrator().HasColumn("of_tunnel_relays", "compute_gateway_url"))
	require.True(t, db.Migrator().HasIndex(&fixtures.Tunnel{}, "idx_of_tunnels_compute_node_id"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300004))
	type legacyComputeDeployment struct {
		ID             uint
		ExecutorNodeID uint
		Placement      *string
		DrainingUntil  *time.Time
	}
	var upgraded legacyComputeDeployment
	require.NoError(t, db.Table("of_compute_deployments").First(&upgraded, 1).Error)
	require.Nil(t, upgraded.Placement)
	require.EqualValues(t, 1, upgraded.ExecutorNodeID)
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611300003))
	require.False(t, db.Migrator().HasColumn(&fixtures.ComputeDeployment{}, "placement"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300004))
	require.NoError(t, db.Table("of_compute_deployments").First(&upgraded, 1).Error)
	require.EqualValues(t, 1, upgraded.ExecutorNodeID)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300005))
	require.True(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "ofc_peer_links_json"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300006))
	require.True(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "ofc_peer_links_at"))
	require.NoError(t, db.Exec(`INSERT INTO of_compute_replicas
		(deployment_id, executor_node_id, revision)
		VALUES (1, 2, 1)`).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300012))
	require.NoError(t, db.Create(&analytics.ComputeMetricSnapshot{
		ID: 1, ProjectID: projectCompute.ID, NodeID: "executor", CapturedAt: time.Now().UTC(),
		ComputeExecutionSample: analytics.ComputeExecutionSample{DeploymentID: 1, Executions: 1},
	}).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612010002))
	require.False(t, db.Migrator().HasColumn(&fixtures.Tunnel{}, "compute_node_id"))
	require.False(t, db.Migrator().HasColumn(&fixtures.Tunnel{}, "compute_call_seed"))
	require.True(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "host_fingerprint"))
	require.True(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "compute_invoke_socket"))
	require.True(t, db.Migrator().HasTable("of_compute_relay_attachments"))
	require.True(t, db.Migrator().HasTable(&fixtures.ComputePathObservation{}))
	require.NoError(t, db.Exec(`UPDATE of_performance_policies SET settings_json = ?
		WHERE preset_key = 'default'`, `{"ofc_peer_port":9443,"cache_disk_capacity_mib":256,"ofc_disk_capacity_mib":0}`).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_nodes (node_id, name, access_token) VALUES ('ofc-legacy', 'OFC legacy', 'fixture-ofc-legacy')`).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612010005))
	require.True(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "ofc_peer_listen_port"))
	var legacyPort int
	require.NoError(t, db.Raw("SELECT ofc_peer_listen_port FROM of_nodes WHERE node_id = 'ofc-legacy'").Scan(&legacyPort).Error)
	require.Equal(t, 9443, legacyPort)
	require.NoError(t, db.Exec(`INSERT INTO of_nodes (node_id, name, access_token) VALUES ('ofc-new', 'OFC new', 'fixture-ofc-new')`).Error)
	var newPort int
	require.NoError(t, db.Raw("SELECT ofc_peer_listen_port FROM of_nodes WHERE node_id = 'ofc-new'").Scan(&newPort).Error)
	require.Equal(t, cpnode.DefaultOFCPeerPort, newPort)
	var policySettings string
	require.NoError(t, db.Raw("SELECT settings_json FROM of_performance_policies WHERE preset_key = 'default'").Scan(&policySettings).Error)
	require.JSONEq(t, "{}", policySettings)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612010006))
	require.False(t, db.Migrator().HasColumn("of_tunnel_relays", "compute_gateway_url"))
	var legacyConnection struct {
		ComputeConnectionMode string
		ComputeRelayPoolID    uint
		OwnerUserID           uint64
	}
	require.NoError(t, db.Table("of_nodes").Select("compute_connection_mode", "compute_relay_pool_id").
		Where("node_id = ?", "ofc-legacy").Take(&legacyConnection).Error)
	require.Empty(t, legacyConnection.ComputeConnectionMode)
	require.Zero(t, legacyConnection.ComputeRelayPoolID)
	require.Error(t, db.Exec(`UPDATE of_nodes SET compute_connection_mode = 'relay' WHERE node_id = 'ofc-legacy'`).Error)
	require.NoError(t, db.Exec(`UPDATE of_nodes SET compute_connection_mode = 'relay', compute_relay_pool_id = 1 WHERE node_id = 'ofc-legacy'`).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020001))
	require.NoError(t, db.Table("of_compute_deployments").Select("id", "draining_until").First(&upgraded, 1).Error)
	require.Nil(t, upgraded.DrainingUntil)
	require.NoError(t, db.Table("of_compute_deployments").Where("id = ?", 1).Update("draining_until", time.Now().UTC()).Error)
	require.NoError(t, db.Table("of_compute_deployments").Select("id", "draining_until").First(&upgraded, 1).Error)
	require.NotNil(t, upgraded.DrainingUntil)
	var owner fixtures.User
	require.NoError(t, db.Where("username = ?", "admin").Take(&owner).Error)
	require.True(t, owner.IsActive && owner.IsAdmin)
	ownerID := owner.ID
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020007))
	require.NoError(t, db.First(&projectCompute, projectCompute.ID).Error)
	require.EqualValues(t, ownerID, projectCompute.OwnerUserID)
	require.NoError(t, db.Table("of_pages_projects").Select("owner_user_id").Where("id = 901").Take(&project).Error)
	require.EqualValues(t, ownerID, project.OwnerUserID)
	require.NoError(t, db.Table("of_nodes").Where("node_id = ?", "ofc-legacy").Take(&legacyConnection).Error)
	require.EqualValues(t, ownerID, legacyConnection.OwnerUserID)
	require.True(t, db.Migrator().HasIndex(&fixtures.OpenFlareNodeTag{}, "uidx_of_node_tags_owner_slug"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020009))
	require.True(t, db.Migrator().HasTable(&fixtures.ComputeTarget{}))
	require.True(t, db.Migrator().HasColumn(&fixtures.ProxyRoute{}, "compute_region_id"))
	require.NoError(t, db.Create(&fixtures.ComputeTarget{ProjectID: projectCompute.ID, DeploymentID: 1, Revision: 1}).Error)
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612020008))
	require.False(t, db.Migrator().HasTable(&fixtures.ComputeTarget{}))
	require.False(t, db.Migrator().HasColumn(&fixtures.ProxyRoute{}, "compute_region_id"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020009))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020010))
	require.True(t, db.Migrator().HasColumn(&fixtures.TunnelService{}, "edge_node_id"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612020009))
	require.False(t, db.Migrator().HasColumn(&fixtures.TunnelService{}, "edge_node_id"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020011))
	require.True(t, db.Migrator().HasColumn(&fixtures.ComputeDeployment{}, "last_targeted_at"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612020010))
	require.False(t, db.Migrator().HasColumn(&fixtures.ComputeDeployment{}, "last_targeted_at"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020013))
	require.False(t, db.Migrator().HasColumn(&fixtures.ComputeProject{}, "active_deployment_id"))
	require.False(t, db.Migrator().HasColumn(&fixtures.ComputeProject{}, "pending_deployment_id"))
	require.False(t, db.Migrator().HasColumn(&fixtures.ComputeProject{}, "release_sequence"))
	require.False(t, db.Migrator().HasColumn(&fixtures.ComputeDeployment{}, "executor_node_id"))
	require.False(t, db.Migrator().HasColumn(&fixtures.ComputeDeployment{}, "placement"))
	require.False(t, db.Migrator().HasColumn(&fixtures.ComputeDeployment{}, "draining_until"))
	require.False(t, db.Migrator().HasColumn(&fixtures.ComputePreparation{}, "reserved_until"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612020011))
	require.True(t, db.Migrator().HasColumn(&fixtures.ComputeProject{}, "active_deployment_id"))
	require.True(t, db.Migrator().HasColumn(&fixtures.ComputeDeployment{}, "executor_node_id"))
	require.True(t, db.Migrator().HasColumn(&fixtures.ComputePreparation{}, "reserved_until"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020013))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612010006))
	require.False(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "owner_user_id"))
	require.False(t, db.Migrator().HasColumn(&fixtures.ComputeDeployment{}, "draining_until"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612010005))
	require.True(t, db.Migrator().HasColumn("of_tunnel_relays", "compute_gateway_url"))
	require.False(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "compute_relay_pool_id"))
	require.False(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "compute_connection_mode"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611300012))
	require.False(t, db.Migrator().HasTable(&fixtures.ComputePathObservation{}))
	require.False(t, db.Migrator().HasTable("of_compute_relay_attachments"))
	require.False(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "host_fingerprint"))
	require.True(t, db.Migrator().HasColumn(&fixtures.Tunnel{}, "compute_node_id"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611300006))
	require.False(t, db.Migrator().HasTable(&analytics.ComputeMetricSnapshot{}))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611300005))
	require.False(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "ofc_peer_links_at"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611300004))
	require.False(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "ofc_peer_links_json"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611290006))
	require.False(t, db.Migrator().HasColumn(&fixtures.Tunnel{}, "compute_node_id"))
	require.False(t, db.Migrator().HasColumn(&fixtures.ProxyRoute{}, "compute_project_id"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611290005))
	require.False(t, db.Migrator().HasTable(&fixtures.ComputePreparation{}))
	require.False(t, db.Migrator().HasTable(&fixtures.ComputeDeployment{}))
	require.False(t, db.Migrator().HasTable(&fixtures.ComputeProject{}))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611290004))
	require.False(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "ofc_peer_port"))
	require.False(t, db.Migrator().HasColumn(&fixtures.OpenFlareNode{}, "ofc_peer_certificate"))

	require.NoError(t, goose.DownTo(sqlDB, directory, 202611280004))
	require.False(t, db.Migrator().HasColumn("of_pages_deployments", "ofpd_upload_id"))
	require.ErrorIs(t, db.Where("task_type = ?", "of_pages_ofpd_backfill").First(&model.Schedule{}).Error, gorm.ErrRecordNotFound)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611290004))
}
