// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareTunnelConsoleRoutes(apiGroup *gin.RouterGroup) {
	poolRoute := apiGroup.Group("/tunnel-pools")
	poolRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(poolRoute, "GET", tunnel.ListPoolsHandler)
		poolRoute.GET("/:id", tunnel.GetPoolHandler)
		httpx.RegisterCollection(poolRoute, "POST", tunnel.CreatePoolHandler)
		poolRoute.POST("/:id/update", tunnel.UpdatePoolHandler)
		poolRoute.POST("/:id/delete", tunnel.DeletePoolHandler)
	}

	relayRoute := apiGroup.Group("/tunnel-relays")
	relayRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(relayRoute, "GET", tunnel.ListRelaysHandler)
		httpx.RegisterCollection(relayRoute, "POST", tunnel.CreateRelayHandler)
		relayRoute.GET("/bootstrap-token", tunnel.GetRelayBootstrapTokenHandler)
		relayRoute.POST("/bootstrap-token/rotate", tunnel.RotateRelayBootstrapTokenHandler)
		relayRoute.GET("/release", tunnel.GetTunnelReleaseHandler)
		relayRoute.GET("/:id", tunnel.GetRelayHandler)
		relayRoute.GET("/:id/deploy", tunnel.GetRelayDeployHandler)
		relayRoute.POST("/:id/update", tunnel.UpdateRelayHandler)
		relayRoute.POST("/:id/delete", tunnel.DeleteRelayHandler)
		relayRoute.POST("/:id/rotate-token", tunnel.RotateRelayTokenHandler)
		relayRoute.POST("/:id/drain", tunnel.SetRelayDrainingHandler)
		relayRoute.POST("/:id/quarantine", tunnel.QuarantineRelayHandler)
		relayRoute.POST("/:id/unquarantine", tunnel.UnquarantineRelayHandler)
		relayRoute.POST("/:id/update-binary", tunnel.RequestRelayBinaryUpdateHandler)
	}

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
