// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package publication

import (
	"encoding/json"
	"testing"

	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildSnapshotRoutesPages(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	projectID, deploymentID := uint(901), uint(902)
	checksum := "abc123checksum"
	require.NoError(t, conn.Exec(`INSERT INTO of_pages_projects
		(id, name, slug, enabled, spa_fallback_enabled, spa_fallback_path, root_dir, entry_file, active_deployment_id)
		VALUES (?, 'Speed Test', 'speedtest', true, true, '/index.html', 'public/site', 'index.html', ?)`, projectID, deploymentID).Error)
	require.NoError(t, conn.Exec(`INSERT INTO of_pages_deployments
		(id, project_id, deployment_number, checksum, status, artifact_path, file_count, total_size)
		VALUES (?, ?, 1, ?, 'active', '', 1, 12)`, deploymentID, projectID, checksum).Error)

	route := &model.ProxyRoute{
		SiteName:       "speedtest",
		OriginURL:      "openflare-pages://project/901",
		Upstreams:      `["openflare-pages://project/901"]`,
		Enabled:        true,
		UpstreamType:   "pages",
		PagesProjectID: &projectID,
	}
	require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
	createSnapshotZoneDomains(t, ctx, route, "speedtest.arctel.net")

	bundle, err := buildCurrentConfigBundle(ctx)
	require.NoError(t, err)
	require.Len(t, bundle.SnapshotRoutes, 1)

	snapshotRoute := bundle.SnapshotRoutes[0]
	assert.Equal(t, "pages", snapshotRoute.UpstreamType)
	assert.Equal(t, "openflare-pages://project/901", snapshotRoute.OriginURL)
	require.NotNil(t, snapshotRoute.PagesDeployment)
	assert.Equal(t, deploymentID, snapshotRoute.PagesDeployment.DeploymentID)
	assert.Equal(t, checksum, snapshotRoute.PagesDeployment.Checksum)
	assert.Equal(t, "__OPENFLARE_PAGES_DIR__/projects/901/current/public/site", snapshotRoute.PagesDeployment.LocalRoot)

	_, err = renderSnapshotConfig(bundle.SnapshotJSON, nil)
	require.NoError(t, err)

	var decoded struct {
		Routes []struct {
			PagesDeployment *edgeconfig.PagesDeployment `json:"pages_deployment"`
		} `json:"routes"`
	}
	require.NoError(t, json.Unmarshal([]byte(bundle.SnapshotJSON), &decoded))
	require.NotNil(t, decoded.Routes[0].PagesDeployment)
}

func TestComputeRouteSnapshotContainsBindingAndClosedFallback(t *testing.T) {
	t.Cleanup(setupConfigVersionTestDB(t))
	ctx := t.Context()
	projectID := uint(23)
	route := &model.ProxyRoute{
		SiteName: "function", OriginURL: "http://previous.example.com", Enabled: true,
		UpstreamType: edgeconfig.UpstreamTypeCompute, ComputeProjectID: &projectID,
	}
	require.NoError(t, cpsite.CreateProxyRouteRecord(ctx, route))
	createSnapshotZoneDomains(t, ctx, route, "function.arctel.net")
	bundle, err := buildCurrentConfigBundle(ctx)
	require.NoError(t, err)
	require.Len(t, bundle.SnapshotRoutes, 1)
	ref := bundle.SnapshotRoutes[0]
	require.Equal(t, &projectID, ref.ComputeProjectID)
	require.Equal(t, edgeconfig.UpstreamTypeCompute, ref.UpstreamType)
	require.Empty(t, ref.OriginURL)
	require.Empty(t, ref.Upstreams)
}
