// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestNormalizeCachePurgeInput(t *testing.T) {
	mode, target, err := normalizeCachePurgeInput(CachePurgeInput{Mode: " SITE ", Target: "/ignored"})
	require.NoError(t, err)
	require.Equal(t, protocol.CachePurgeModeSite, mode)
	require.Empty(t, target)

	mode, target, err = normalizeCachePurgeInput(CachePurgeInput{Mode: "prefix", Target: " /assets/ "})
	require.NoError(t, err)
	require.Equal(t, protocol.CachePurgeModePrefix, mode)
	require.Equal(t, "/assets/", target)

	mode, target, err = normalizeCachePurgeInput(CachePurgeInput{Mode: "url", Target: "/assets/app.js?v=1"})
	require.NoError(t, err)
	require.Equal(t, protocol.CachePurgeModeURL, mode)
	require.Equal(t, "/assets/app.js?v=1", target)

	for _, invalid := range []CachePurgeInput{
		{Mode: "all"},
		{Mode: "prefix", Target: ""},
		{Mode: "url", Target: ""},
		{Mode: "prefix", Target: "assets/"},
		{Mode: "prefix", Target: "/assets/../secret"},
		{Mode: "url", Target: "https://example.com/app.js"},
		{Mode: "url", Target: "/a/%2e%2e/secret?v=1"},
		{Mode: "url", Target: "/a/b c"},
		{Mode: "url", Target: "/assets/app.js#top"},
		{Mode: "url", Target: "/" + strings.Repeat("a", maxCacheScopePathLength)},
		{Mode: "prefix", Target: "/" + strings.Repeat("a", maxCacheScopePathLength)},
	} {
		_, _, err = normalizeCachePurgeInput(invalid)
		require.Error(t, err, "%+v", invalid)
	}
}

func TestPurgeProxyRouteCacheEmitsEvent(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, database *gorm.DB) {
		route := fixtures.ProxyRoute{SiteName: "purge-demo", Enabled: true, OriginURL: "http://127.0.0.1:8080"}
		require.NoError(t, database.Create(&route).Error)

		zone := fixtures.Zone{Domain: "example.com"}
		require.NoError(t, database.Create(&zone).Error)
		for _, domain := range []string{"cdn.example.com", "*.static.example.com"} {
			require.NoError(t, database.Create(&fixtures.ZoneDomain{
				ZoneID: zone.ID, ProxyRouteID: &route.ID, Domain: domain,
			}).Error)
		}
		for _, host := range []string{" ", "*.static.example.com", "elsewhere.example.com", "x.y.static.example.com", "cdn.example.com:443"} {
			_, err := PurgeProxyRouteCache(t.Context(), route.ID, CachePurgeInput{Mode: "site", Host: host})
			require.Error(t, err, host)
		}

		var got []protocol.CachePurgeCommand
		listener.OnEdgeCachePurgeRequested(func(_ context.Context, event listener.EdgeCachePurgeRequested) {
			got = append(got, event.Command)
		})

		result, err := PurgeProxyRouteCache(t.Context(), route.ID, CachePurgeInput{
			Mode:   "prefix",
			Host:   "CDN.Example.com.",
			Target: "/assets/",
		})
		require.NoError(t, err)
		require.Equal(t, route.ID, result.RouteID)
		require.Equal(t, "prefix", result.Mode)
		require.Equal(t, "/assets/", result.Target)
		require.NotEmpty(t, result.RequestID)
		require.NotEmpty(t, got)
		last := got[len(got)-1]
		require.Equal(t, uint64(route.ID), last.RouteID)
		require.Equal(t, "cdn.example.com", last.Host)
		require.Equal(t, "prefix", last.Mode)
		require.Equal(t, "/assets/", last.Target)
		require.Equal(t, result.RequestID, last.RequestID)

		_, err = PurgeProxyRouteCache(t.Context(), route.ID+999, CachePurgeInput{Mode: "site"})
		require.Error(t, err)

		require.EqualValues(t, 1, last.Generation)
		exact, err := PurgeProxyRouteCache(t.Context(), route.ID, CachePurgeInput{Mode: "url", Host: "abc.static.example.com", Target: "/assets/app.js?sign=private"})
		require.NoError(t, err)
		require.EqualValues(t, 2, exact.PurgeGeneration)
		require.Equal(t, "/assets/app.js?sign=private", got[len(got)-1].Target)
		routes, err := cpsite.ListSnapshotRoutes(t.Context())
		require.NoError(t, err)
		require.Len(t, routes, 1)
		var history []protocol.CachePurgeCommand
		require.NoError(t, json.Unmarshal([]byte(routes[0].CachePurgeHistory), &history))
		require.Len(t, history, 2)
		replay := history[1]
		require.True(t, replay.PathOnly)
		require.Equal(t, "abc.static.example.com", replay.Host)
		require.Equal(t, "/assets/app.js", replay.Target)
		require.Equal(t, exact.RequestID, replay.RequestID)
		siteRes, err := PurgeProxyRouteCache(t.Context(), route.ID, CachePurgeInput{Mode: "site"})
		require.NoError(t, err)
		require.EqualValues(t, 3, siteRes.PurgeGeneration)

		siteRes2, err := PurgeProxyRouteCache(t.Context(), route.ID, CachePurgeInput{Mode: "site"})
		require.NoError(t, err)
		require.EqualValues(t, 4, siteRes2.PurgeGeneration)
		for range 17 {
			_, err = cpsite.RecordCachePurge(t.Context(), protocol.CachePurgeCommand{
				RouteID: uint64(route.ID), Mode: "prefix", Target: "/public/",
			})
			require.NoError(t, err)
		}
		routes, err = cpsite.ListSnapshotRoutes(t.Context())
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal([]byte(routes[0].CachePurgeHistory), &history))
		require.Len(t, history, 16)
		require.EqualValues(t, 6, history[0].Generation)
		require.EqualValues(t, 21, history[15].Generation)

		// Oversized target collapses to a route-wide site purge with host cleared.
		oversized := "/" + strings.Repeat("a", 4097)
		_, err = cpsite.RecordCachePurge(t.Context(), protocol.CachePurgeCommand{
			RouteID: uint64(route.ID), Host: "cdn.example.com", Mode: protocol.CachePurgeModePrefix, Target: oversized,
		})
		require.NoError(t, err)
		routes, err = cpsite.ListSnapshotRoutes(t.Context())
		require.NoError(t, err)
		history = nil
		require.NoError(t, json.Unmarshal([]byte(routes[0].CachePurgeHistory), &history))
		require.Len(t, history, 1)
		require.Equal(t, protocol.CachePurgeModeSite, history[0].Mode)
		require.Empty(t, history[0].Host)
		require.Empty(t, history[0].Target)
		require.False(t, history[0].PathOnly)
	})
}
