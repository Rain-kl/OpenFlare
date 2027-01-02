// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"context"
	"strings"
	"testing"

	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupProxyRouteTestDB(t *testing.T) func() {
	t.Helper()
	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(
		&fixtures.ProxyRoute{},
		&fixtures.OpenFlarePoWPolicy{},
		&fixtures.Origin{},
		&fixtures.Zone{},
		&fixtures.ZoneDomain{},
		&fixtures.TLSCertificate{},
	))
	db.SetDB(sqliteDB)
	return func() { db.SetDB(nil) }
}

func createZoneDomain(t *testing.T, ctx context.Context, domain string, certID *uint) *fixtures.ZoneDomain {
	t.Helper()
	zone := &fixtures.Zone{Domain: "example.com"}
	var existing fixtures.Zone
	if err := db.DB(ctx).Where("domain = ?", zone.Domain).First(&existing).Error; err == nil {
		zone = &existing
	} else {
		require.NoError(t, db.DB(ctx).Create(zone).Error)
	}
	item := &fixtures.ZoneDomain{ZoneID: zone.ID, Domain: domain, CertID: certID}
	require.NoError(t, db.DB(ctx).Create(item).Error)
	return item
}

func TestCreateProxyRouteBindsZoneDomains(t *testing.T) {
	cleanup := setupProxyRouteTestDB(t)
	defer cleanup()
	ctx := context.Background()
	domainA := createZoneDomain(t, ctx, "api.example.com", nil)
	domainB := createZoneDomain(t, ctx, "www.example.com", nil)

	view, err := CreateProxyRoute(ctx, Input{SiteName: "api", ZoneDomainIDs: []uint{domainA.ID, domainB.ID}, OriginURL: "http://origin.example.com:8080", Enabled: true})
	require.NoError(t, err)
	assert.Equal(t, []uint{domainA.ID, domainB.ID}, view.ZoneDomainIDs)
	require.Len(t, view.ZoneDomains, 2)
	assert.Equal(t, "api.example.com", view.ZoneDomains[0].Domain)
}

func TestCreateProxyRouteRejectsInvalidZoneDomainBindings(t *testing.T) {
	cleanup := setupProxyRouteTestDB(t)
	defer cleanup()
	ctx := context.Background()
	domain := createZoneDomain(t, ctx, "api.example.com", nil)
	base := Input{SiteName: "api", OriginURL: "http://origin.example.com:8080"}

	_, err := CreateProxyRoute(ctx, base)
	require.EqualError(t, err, errProxyRouteZoneDomainsRequired)
	base.ZoneDomainIDs = []uint{domain.ID, domain.ID}
	_, err = CreateProxyRoute(ctx, base)
	require.EqualError(t, err, errProxyRouteZoneDomainDuplicate)

	first, err := CreateProxyRoute(ctx, Input{SiteName: "first", ZoneDomainIDs: []uint{domain.ID}, OriginURL: "http://origin.example.com:8080"})
	require.NoError(t, err)
	_, err = CreateProxyRoute(ctx, Input{SiteName: "second", ZoneDomainIDs: []uint{domain.ID}, OriginURL: "http://other.example.com:8080"})
	require.Error(t, err)
	require.NoError(t, DeleteProxyRoute(ctx, first.ID))
}

func TestCreateProxyRouteHTTPSRequiresCoveringCertificate(t *testing.T) {
	cleanup := setupProxyRouteTestDB(t)
	defer cleanup()
	ctx := context.Background()
	domain := createZoneDomain(t, ctx, "api.example.com", nil)
	_, err := CreateProxyRoute(ctx, Input{SiteName: "api", ZoneDomainIDs: []uint{domain.ID}, OriginURL: "http://origin.example.com:8080", EnableHTTPS: true})
	require.EqualError(t, err, errProxyRouteCertRequired)
}

func TestPagesRouteLocksAndRevalidatesTargetProject(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	domain := createZoneDomain(t, ctx, "pages.example.com", nil)
	activeDeploymentID := uint(99)
	projectID := uint(901)
	require.NoError(t, conn.Exec(`INSERT INTO of_pages_projects (id, name, slug, enabled, active_deployment_id)
		VALUES (?, 'Pages', 'pages', true, ?)`, projectID, activeDeploymentID).Error)

	view, err := CreateProxyRoute(ctx, Input{
		SiteName:       "pages",
		ZoneDomainIDs:  []uint{domain.ID},
		UpstreamType:   edgeconfig.UpstreamTypePages,
		PagesProjectID: &projectID,
		Enabled:        true,
	})
	require.NoError(t, err)
	require.NotNil(t, view.PagesProjectID)
	assert.Equal(t, projectID, *view.PagesProjectID)

	require.NoError(t, conn.Exec("DELETE FROM of_pages_projects WHERE id = ?", projectID).Error)
	route := &cpsite.ProxyRoute{UpstreamType: edgeconfig.UpstreamTypePages, PagesProjectID: &projectID}
	err = db.WithinTx(ctx, func(txCtx context.Context) error {
		return lockPagesProjectsForRouteMutation(txCtx, 0, route)
	})
	require.EqualError(t, err, errProxyRoutePagesNotFound)
}

func TestRouteCanMoveAwayFromAlreadyMissingPagesProject(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	missingProjectID := uint(404)
	route := &cpsite.ProxyRoute{UpstreamType: "direct"}

	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		return lockPagesProjectsForRouteMutation(txCtx, missingProjectID, route)
	})
	require.NoError(t, err)
}

func TestComputeRouteBindsProjectWithoutOrigin(t *testing.T) {
	t.Cleanup(setupProxyRouteTestDB(t))
	ctx := t.Context()
	require.NoError(t, db.DB(ctx).AutoMigrate(&fixtures.ComputeTarget{}, &fixtures.ComputeTargetNode{}, &fixtures.OpenFlareNodeTag{}, &fixtures.OpenFlareNodeTagBinding{}, &fixtures.ComputeProject{}))
	project, err := cpcompute.CreateProject(ctx, 1, "compute")
	require.NoError(t, err)
	domain := createZoneDomain(t, ctx, "function.example.com", nil)
	input := Input{SiteName: "function", ZoneDomainIDs: []uint{domain.ID}, Enabled: true,
		UpstreamType: edgeconfig.UpstreamTypeCompute, OriginURL: "http://origin.example.com"}
	_, err = CreateProxyRoute(ctx, input)
	require.EqualError(t, err, errProxyRouteComputeProjectRequired)
	input.ComputeProjectID = &project.ID
	view, err := CreateProxyRoute(ctx, input)
	require.NoError(t, err)
	require.NotNil(t, view.ComputeProjectID)
	require.Equal(t, project.ID, *view.ComputeProjectID)
	require.Empty(t, view.OriginURL)
	require.Empty(t, view.UpstreamList)
	input.UpstreamType = edgeconfig.UpstreamTypeDirect
	view, err = UpdateProxyRoute(ctx, view.ID, input)
	require.NoError(t, err)
	require.Nil(t, view.ComputeProjectID)
	require.Equal(t, "http://origin.example.com", view.OriginURL)
}

func TestNormalizeCachePolicyDefaultsAndLegacy(t *testing.T) {
	assert.Empty(t, normalizeCachePolicy(false, "static"))
	// Empty/url on write = legacy all (compat); UI sends static explicitly for new default.
	assert.Equal(t, proxyRouteCachePolicyAll, normalizeCachePolicy(true, ""))
	assert.Equal(t, proxyRouteCachePolicyStatic, normalizeCachePolicy(true, "static"))
	assert.Equal(t, proxyRouteCachePolicyAll, normalizeCachePolicy(true, "url"))
	assert.Equal(t, proxyRouteCachePolicyAll, normalizeCachePolicy(true, "all"))
	assert.Equal(t, proxyRouteCachePolicySuffix, normalizeCachePolicy(true, "suffix"))

	assert.Empty(t, displayCachePolicy(false, "all"))
	assert.Equal(t, proxyRouteCachePolicyAll, displayCachePolicy(true, ""))
	assert.Equal(t, proxyRouteCachePolicyAll, displayCachePolicy(true, "url"))
	assert.Equal(t, proxyRouteCachePolicyStatic, displayCachePolicy(true, "static"))

	rules, err := normalizeCacheRules(true, "url", []string{"css"})
	require.NoError(t, err)
	assert.Empty(t, rules)

	rules, err = normalizeCacheRules(true, "static", nil)
	require.NoError(t, err)
	assert.Empty(t, rules)

	_, err = normalizeCacheRules(true, "suffix", nil)
	require.Error(t, err)
}

func TestNormalizeCacheShareScopeAndPaths(t *testing.T) {
	scope, err := normalizeCacheShareScope(false, "public_paths")
	require.NoError(t, err)
	assert.Empty(t, scope)

	scope, err = normalizeCacheShareScope(true, "")
	require.NoError(t, err)
	assert.Equal(t, edgeconfig.CacheShareScopeOriginExplicit, scope)

	scope, err = normalizeCacheShareScope(true, "edge_protected")
	require.NoError(t, err)
	assert.Equal(t, edgeconfig.CacheShareScopeEdgeProtected, scope)

	_, err = normalizeCacheShareScope(true, "unknown")
	require.EqualError(t, err, errProxyRouteCacheShareScope)

	_, err = normalizeCachePublicPaths(true, edgeconfig.CacheShareScopePublicPaths, nil)
	require.EqualError(t, err, errProxyRouteCachePublicPathsReq)

	paths, err := normalizeCachePublicPaths(true, edgeconfig.CacheShareScopePublicPaths, []string{"/assets/", " /static ", "/assets/"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/assets/", "/static"}, paths)

	paths, err = normalizeCachePublicPaths(true, edgeconfig.CacheShareScopeOriginExplicit, []string{"/assets/"})
	require.NoError(t, err)
	assert.Empty(t, paths)

	_, err = normalizeCacheExcludePaths(true, []string{"/assets/../secret"})
	require.EqualError(t, err, errProxyRouteCachePathTraversal)

	_, err = normalizeCacheExcludePaths(true, []string{"/assets/%2e%2e/secret"})
	require.EqualError(t, err, errProxyRouteCachePathTraversal)

	_, err = normalizeCacheExcludePaths(true, []string{"/assets\\secret"})
	require.EqualError(t, err, errProxyRouteCachePathTraversal)

	_, err = normalizeCacheExcludePaths(true, []string{"assets/"})
	require.EqualError(t, err, errProxyRouteCachePath)

	excluded, err := normalizeCacheExcludePaths(true, []string{"/private/", "/api"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/private/", "/api"}, excluded)

	_, err = normalizeCacheExcludePaths(true, []string{"/" + strings.Repeat("a", maxCacheScopePathLength)})
	require.EqualError(t, err, errProxyRouteCachePathTooLong)

	_, err = normalizeCachePublicPaths(true, edgeconfig.CacheShareScopePublicPaths, []string{"/" + strings.Repeat("a", maxCacheScopePathLength)})
	require.EqualError(t, err, errProxyRouteCachePathTooLong)

	atLimit, err := normalizeCacheExcludePaths(true, []string{"/" + strings.Repeat("a", maxCacheScopePathLength-1)})
	require.NoError(t, err)
	assert.Len(t, atLimit, 1)
}

func TestApplyCachePatchPreservesAndClearsScopeFields(t *testing.T) {
	route := &cpsite.ProxyRoute{
		CacheEnabled:      true,
		CachePolicy:       "static",
		CacheRules:        "[]",
		CacheShareScope:   "public_paths",
		CachePublicPaths:  `["/assets/"]`,
		CacheExcludePaths: `["/private/"]`,
	}
	newExclude := []string{"/download/"}
	require.NoError(t, applyCachePatch(route, SettingsPatch{CacheExcludePaths: &newExclude}))
	assert.Equal(t, "public_paths", route.CacheShareScope)
	assert.Equal(t, `["/assets/"]`, route.CachePublicPaths)
	assert.Equal(t, `["/download/"]`, route.CacheExcludePaths)

	disabled := false
	require.NoError(t, applyCachePatch(route, SettingsPatch{CacheEnabled: &disabled}))
	assert.False(t, route.CacheEnabled)
	assert.Empty(t, route.CacheShareScope)
	assert.Equal(t, "[]", route.CachePublicPaths)
	assert.Equal(t, "[]", route.CacheExcludePaths)
}
