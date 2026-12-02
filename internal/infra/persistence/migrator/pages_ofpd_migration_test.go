// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package migrator

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/glebarez/sqlite"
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
	require.True(t, db.Migrator().HasColumn(&model.PagesProject{}, "release_sequence"))
	require.True(t, db.Migrator().HasColumn(&model.PagesDeployment{}, "ofpd_upload_id"))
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
	var project model.PagesProject
	require.NoError(t, db.First(&project, 901).Error)
	require.NotNil(t, project.OFPDDeploymentID)
	require.EqualValues(t, 903, *project.OFPDDeploymentID)
	require.EqualValues(t, 7, project.OFPDReleaseSequence)

	require.NoError(t, goose.UpTo(sqlDB, directory, 202611290005))
	require.True(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "ofc_peer_port"))
	require.True(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "ofc_peer_certificate"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611290006))
	projectCompute := model.ComputeProject{Name: "fixture"}
	require.NoError(t, db.Omit("OwnerUserID").Create(&projectCompute).Error)
	deployment := model.ComputeDeployment{ProjectID: projectCompute.ID, ExecutorNodeID: 1, UploadID: 10, Runtime: "fixture", PackageSHA256: strings.Repeat("a", 64), PackageSize: 123}
	require.NoError(t, db.Omit("Placement", "DrainingUntil", "LastTargetedAt").Create(&deployment).Error)
	require.NoError(t, db.Omit("RegionID", "Serving", "RetireAt").Create(&model.ComputePreparation{
		DeploymentID: deployment.ID, ExecutorNodeID: deployment.ExecutorNodeID, Revision: 1, Attempt: 2,
	}).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300001))
	require.True(t, db.Migrator().HasColumn(&model.ProxyRoute{}, "compute_project_id"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300002))
	require.True(t, db.Migrator().HasColumn(&model.Tunnel{}, "compute_call_seed"))
	require.True(t, db.Migrator().HasColumn(&model.TunnelRelay{}, "compute_gateway_url"))
	require.True(t, db.Migrator().HasIndex(&model.Tunnel{}, "idx_of_tunnels_compute_node_id"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300004))
	var upgraded model.ComputeDeployment
	require.NoError(t, db.First(&upgraded, deployment.ID).Error)
	require.Nil(t, upgraded.Placement)
	require.Equal(t, deployment.ExecutorNodeID, upgraded.ExecutorNodeID)
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611300003))
	require.False(t, db.Migrator().HasColumn(&model.ComputeDeployment{}, "placement"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300004))
	require.NoError(t, db.First(&upgraded, deployment.ID).Error)
	require.Equal(t, deployment.ExecutorNodeID, upgraded.ExecutorNodeID)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300005))
	require.True(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "ofc_peer_links_json"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300006))
	require.True(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "ofc_peer_links_at"))
	require.NoError(t, db.Omit("RegionID", "Serving", "RetireAt").Create(&model.ComputePreparation{
		DeploymentID: deployment.ID, ExecutorNodeID: 2, Revision: 1,
	}).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611300012))
	require.NoError(t, db.Create(&analytics.ComputeMetricSnapshot{
		ID: 1, ProjectID: projectCompute.ID, NodeID: "executor", CapturedAt: time.Now().UTC(),
		ComputeExecutionSample: analytics.ComputeExecutionSample{DeploymentID: deployment.ID, Executions: 1},
	}).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612010002))
	require.False(t, db.Migrator().HasColumn(&model.Tunnel{}, "compute_node_id"))
	require.False(t, db.Migrator().HasColumn(&model.Tunnel{}, "compute_call_seed"))
	require.True(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "host_fingerprint"))
	require.True(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "compute_invoke_socket"))
	require.True(t, db.Migrator().HasTable(&model.ComputeRelayAttachment{}))
	require.True(t, db.Migrator().HasTable(&model.ComputePathObservation{}))
	require.NoError(t, db.Exec(`UPDATE of_performance_policies SET settings_json = ?
		WHERE preset_key = 'default'`, `{"ofc_peer_port":9443,"cache_disk_capacity_mib":256,"ofc_disk_capacity_mib":0}`).Error)
	require.NoError(t, db.Exec(`INSERT INTO of_nodes (node_id, name, access_token) VALUES ('ofc-legacy', 'OFC legacy', 'fixture-ofc-legacy')`).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612010005))
	require.True(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "ofc_peer_listen_port"))
	var legacyPort int
	require.NoError(t, db.Raw("SELECT ofc_peer_listen_port FROM of_nodes WHERE node_id = 'ofc-legacy'").Scan(&legacyPort).Error)
	require.Equal(t, 9443, legacyPort)
	require.NoError(t, db.Exec(`INSERT INTO of_nodes (node_id, name, access_token) VALUES ('ofc-new', 'OFC new', 'fixture-ofc-new')`).Error)
	var newPort int
	require.NoError(t, db.Raw("SELECT ofc_peer_listen_port FROM of_nodes WHERE node_id = 'ofc-new'").Scan(&newPort).Error)
	require.Equal(t, model.DefaultOFCPeerPort, newPort)
	var policySettings string
	require.NoError(t, db.Raw("SELECT settings_json FROM of_performance_policies WHERE preset_key = 'default'").Scan(&policySettings).Error)
	require.JSONEq(t, "{}", policySettings)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612010006))
	require.False(t, db.Migrator().HasColumn(&model.TunnelRelay{}, "compute_gateway_url"))
	var legacyConnection model.OpenFlareNode
	require.NoError(t, db.Select("compute_connection_mode", "compute_relay_pool_id").
		Where("node_id = ?", "ofc-legacy").Take(&legacyConnection).Error)
	require.Empty(t, legacyConnection.ComputeConnectionMode)
	require.Zero(t, legacyConnection.ComputeRelayPoolID)
	require.Error(t, db.Exec(`UPDATE of_nodes SET compute_connection_mode = 'relay' WHERE node_id = 'ofc-legacy'`).Error)
	require.NoError(t, db.Exec(`UPDATE of_nodes SET compute_connection_mode = 'relay', compute_relay_pool_id = 1 WHERE node_id = 'ofc-legacy'`).Error)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020001))
	require.NoError(t, db.Select("id", "draining_until").First(&upgraded, deployment.ID).Error)
	require.Nil(t, upgraded.DrainingUntil)
	require.NoError(t, db.Model(&upgraded).Update("draining_until", time.Now().UTC()).Error)
	require.NoError(t, db.Select("id", "draining_until").First(&upgraded, deployment.ID).Error)
	require.NotNil(t, upgraded.DrainingUntil)
	var owner model.User
	require.NoError(t, db.Where("username = ?", "admin").Take(&owner).Error)
	require.True(t, owner.IsActive && owner.IsAdmin)
	ownerID := owner.ID
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020007))
	require.NoError(t, db.First(&projectCompute, projectCompute.ID).Error)
	require.EqualValues(t, ownerID, projectCompute.OwnerUserID)
	require.NoError(t, db.First(&project, project.ID).Error)
	require.EqualValues(t, ownerID, project.OwnerUserID)
	require.NoError(t, db.Where("node_id = ?", "ofc-legacy").Take(&legacyConnection).Error)
	require.EqualValues(t, ownerID, legacyConnection.OwnerUserID)
	require.True(t, db.Migrator().HasIndex(&model.OpenFlareNodeTag{}, "uidx_of_node_tags_owner_slug"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020009))
	require.True(t, db.Migrator().HasTable(&model.ComputeTarget{}))
	require.True(t, db.Migrator().HasColumn(&model.ProxyRoute{}, "compute_region_id"))
	require.NoError(t, db.Create(&model.ComputeTarget{ProjectID: projectCompute.ID, DeploymentID: deployment.ID, Revision: 1}).Error)
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612020008))
	require.False(t, db.Migrator().HasTable(&model.ComputeTarget{}))
	require.False(t, db.Migrator().HasColumn(&model.ProxyRoute{}, "compute_region_id"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020009))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020010))
	require.True(t, db.Migrator().HasColumn(&model.TunnelService{}, "edge_node_id"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612020009))
	require.False(t, db.Migrator().HasColumn(&model.TunnelService{}, "edge_node_id"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020011))
	require.True(t, db.Migrator().HasColumn(&model.ComputeDeployment{}, "last_targeted_at"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612020010))
	require.False(t, db.Migrator().HasColumn(&model.ComputeDeployment{}, "last_targeted_at"))
	require.NoError(t, goose.UpTo(sqlDB, directory, 202612020011))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612010006))
	require.False(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "owner_user_id"))
	require.False(t, db.Migrator().HasColumn(&model.ComputeDeployment{}, "draining_until"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202612010005))
	require.True(t, db.Migrator().HasColumn(&model.TunnelRelay{}, "compute_gateway_url"))
	require.False(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "compute_relay_pool_id"))
	require.False(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "compute_connection_mode"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611300012))
	require.False(t, db.Migrator().HasTable(&model.ComputePathObservation{}))
	require.False(t, db.Migrator().HasTable(&model.ComputeRelayAttachment{}))
	require.False(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "host_fingerprint"))
	require.True(t, db.Migrator().HasColumn(&model.Tunnel{}, "compute_node_id"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611300006))
	require.False(t, db.Migrator().HasTable(&analytics.ComputeMetricSnapshot{}))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611300005))
	require.False(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "ofc_peer_links_at"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611300004))
	require.False(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "ofc_peer_links_json"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611290006))
	require.False(t, db.Migrator().HasColumn(&model.Tunnel{}, "compute_node_id"))
	require.False(t, db.Migrator().HasColumn(&model.ProxyRoute{}, "compute_project_id"))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611290005))
	require.False(t, db.Migrator().HasTable(&model.ComputePreparation{}))
	require.False(t, db.Migrator().HasTable(&model.ComputeDeployment{}))
	require.False(t, db.Migrator().HasTable(&model.ComputeProject{}))
	require.NoError(t, goose.DownTo(sqlDB, directory, 202611290004))
	require.False(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "ofc_peer_port"))
	require.False(t, db.Migrator().HasColumn(&model.OpenFlareNode{}, "ofc_peer_certificate"))

	require.NoError(t, goose.DownTo(sqlDB, directory, 202611280004))
	require.False(t, db.Migrator().HasColumn(&model.PagesDeployment{}, "ofpd_upload_id"))
	require.ErrorIs(t, db.Where("task_type = ?", "of_pages_ofpd_backfill").First(&model.Schedule{}).Error, gorm.ErrRecordNotFound)
	require.NoError(t, goose.UpTo(sqlDB, directory, 202611290004))
}
