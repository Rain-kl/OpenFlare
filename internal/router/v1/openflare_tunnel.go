// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareTunnelConsoleRoutes(apiGroup *gin.RouterGroup) {
	tunnelRoute := apiGroup.Group("/tunnels")
	tunnelRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(tunnelRoute, "GET", tunnel.ListTunnelsHandler)
		httpx.RegisterCollection(tunnelRoute, "POST", tunnel.CreateTunnelHandler)
		tunnelRoute.GET("/topology", tunnel.GetTopologyHandler)
		tunnelRoute.GET("/release", tunnel.GetTunnelReleaseHandler)
		tunnelRoute.GET("/:id", tunnel.GetTunnelHandler)
		tunnelRoute.GET("/:id/deploy", tunnel.GetTunnelDeployHandler)
		tunnelRoute.POST("/:id/update", tunnel.UpdateTunnelHandler)
		tunnelRoute.POST("/:id/delete", tunnel.DeleteTunnelHandler)
		tunnelRoute.POST("/:id/rotate-token", tunnel.RotateTunnelTokenHandler)
		tunnelRoute.POST("/:id/quarantine", tunnel.QuarantineTunnelHandler)
		tunnelRoute.POST("/:id/unquarantine", tunnel.UnquarantineTunnelHandler)
		tunnelRoute.POST("/:id/update-binary", tunnel.RequestTunnelBinaryUpdateHandler)
		tunnelRoute.POST("/:id/connectors/:connector_id/revoke", tunnel.RevokeConnectorHandler)
		tunnelRoute.POST("/:id/services", tunnel.CreateTunnelServiceHandler)
		tunnelRoute.POST("/:id/services/:service_id/update", tunnel.UpdateTunnelServiceHandler)
		tunnelRoute.POST("/:id/services/:service_id/delete", tunnel.DeleteTunnelServiceHandler)
	}
}
