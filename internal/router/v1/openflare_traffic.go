// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/origin"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/proxy_route"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/zone"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareTrafficRoutes(apiGroup *gin.RouterGroup) {
	originRoute := apiGroup.Group("/origins")
	originRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(originRoute, "GET", origin.GetOrigins)
		originRoute.GET("/:id", origin.GetOrigin)
		httpx.RegisterCollection(originRoute, "POST", origin.CreateOriginHandler)
		originRoute.POST("/:id/update", origin.UpdateOriginHandler)
		originRoute.POST("/:id/delete", origin.DeleteOriginHandler)
	}

	proxyRouteGroup := apiGroup.Group("/proxy-routes")
	proxyRouteGroup.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(proxyRouteGroup, "GET", proxy_route.GetProxyRoutes)
		proxyRouteGroup.GET("/:id", proxy_route.GetProxyRouteHandler)
		httpx.RegisterCollection(proxyRouteGroup, "POST", proxy_route.CreateProxyRouteHandler)
		proxyRouteGroup.POST("/:id/update", proxy_route.UpdateProxyRouteHandler)
		proxyRouteGroup.POST("/:id/delete", proxy_route.DeleteProxyRouteHandler)
		proxyRouteGroup.POST("/:id/cache/purge", proxy_route.PurgeProxyRouteCacheHandler)
	}

	zoneGroup := apiGroup.Group("/zones")
	zoneGroup.Use(openFlareAdminMiddlewares()...)
	httpx.RegisterCollection(zoneGroup, "GET", zone.ListHandler)
	httpx.RegisterCollection(zoneGroup, "POST", zone.CreateHandler)
	zoneGroup.GET("/:id/overview", zone.GetOverviewHandler)
	zoneGroup.GET("/:id/stats", zone.GetStatsHandler)
	zoneGroup.POST("/:id/update", zone.UpdateHandler)
	zoneGroup.POST("/:id/delete", zone.DeleteHandler)
	zoneGroup.POST("/:id/domains", zone.CreateDomainHandler)
	zoneGroup.POST("/:id/domains/cleanup-unlinked", zone.CleanupUnlinkedDomainsHandler)
	zoneGroup.POST("/:id/domains/:domainId/update", zone.UpdateDomainHandler)
	zoneGroup.POST("/:id/domains/:domainId/delete", zone.DeleteDomainHandler)
}
