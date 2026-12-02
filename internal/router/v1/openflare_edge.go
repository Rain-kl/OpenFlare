// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tunnel"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareEdgeRoutes(apiV1Router *gin.RouterGroup) {
	registerOpenFlareAgentRoutes(apiV1Router)
	registerOpenFlareRelayRoutes(apiV1Router)
	registerOpenFlareTunnelRoutes(apiV1Router)
	registerOpenFlareDNSAgentRoutes(apiV1Router)
}

func registerOpenFlareAgentRoutes(apiV1Router *gin.RouterGroup) {
	agentRoute := apiV1Router.Group("/agent")
	{
		discoveryRoute := agentRoute.Group("/")
		discoveryRoute.Use(agent.RegisterAuth())
		{
			discoveryRoute.POST("/nodes/register", agent.RegisterHandler)
		}

		authorizedRoute := agentRoute.Group("/")
		authorizedRoute.Use(agent.Auth())
		{
			authorizedRoute.GET("/ws", agent.WebSocketHandler)
			authorizedRoute.GET("/config/pull", agent.PullConfigHandler)
			authorizedRoute.POST("/tls/keys", agent.FetchTLSKeysHandler)
			authorizedRoute.POST("/nodes/heartbeat", agent.HeartbeatHandler)
			authorizedRoute.GET("/pages/projects/:project_id/latest/hash", agent.GetPagesProjectLatestHashHandler)
			authorizedRoute.GET("/pages/projects/:project_id/latest/package", agent.DownloadPagesProjectLatestPackageHandler)
			authorizedRoute.GET("/pages/projects/:project_id/deployments/:deployment_id/ofpd", agent.DownloadPagesOFPDHandler)
			authorizedRoute.POST("/pages/projects/:project_id/deployments/:deployment_id/ofpd/seed-lease", agent.ClaimOFCArchiveSeedHandler)
			authorizedRoute.POST("/apply-logs", agent.ReportApplyLogHandler)
			authorizedRoute.POST("/ping/result", agent.ReportPingResultHandler)
			authorizedRoute.POST("/net-probe/result", agent.ReportNetProbeResultHandler)
			authorizedRoute.POST("/exec/result", agent.ReportExecResultHandler)
		}
		registerComputeAgentRoutes(agentRoute)
	}
}

func registerOpenFlareRelayRoutes(apiV1Router *gin.RouterGroup) {
	relayRoute := apiV1Router.Group("/relay")
	{
		discoveryRoute := relayRoute.Group("/")
		discoveryRoute.Use(tunnel.RelayRegisterAuth())
		{
			discoveryRoute.POST("/register", tunnel.RelayRegisterHandler)
		}

		authorizedRoute := relayRoute.Group("/")
		authorizedRoute.Use(tunnel.RelayAuth())
		{
			authorizedRoute.POST("/heartbeat", tunnel.RelayHeartbeatHandler)
			authorizedRoute.GET("/config", tunnel.RelayConfigHandler)
			authorizedRoute.GET("/ws", tunnel.RelayWebSocketHandler)
		}
	}
}

func registerOpenFlareTunnelRoutes(apiV1Router *gin.RouterGroup) {
	tunnelRoute := apiV1Router.Group("/tunnel")
	tunnelRoute.Use(tunnel.TunnelAuth())
	{
		tunnelRoute.POST("/heartbeat", tunnel.TunnelHeartbeatHandler)
		tunnelRoute.GET("/config", tunnel.TunnelConfigHandler)
		tunnelRoute.POST("/attachments", tunnel.TunnelNegotiateAttachmentsHandler)
		tunnelRoute.GET("/ws", tunnel.TunnelWebSocketHandler)
	}
}

func registerOpenFlareDNSAgentRoutes(apiV1Router *gin.RouterGroup) {
	dnsAgentRoute := apiV1Router.Group("/dns-agent")
	{
		discoveryRoute := dnsAgentRoute.Group("/")
		discoveryRoute.Use(smartdns.DNSInstanceRegisterAuth())
		{
			discoveryRoute.POST("/register", smartdns.AgentRegisterHandler)
		}

		authorizedRoute := dnsAgentRoute.Group("/")
		authorizedRoute.Use(smartdns.DNSInstanceAuth())
		{
			authorizedRoute.POST("/heartbeat", smartdns.AgentHeartbeatHandler)
			authorizedRoute.GET("/snapshot", smartdns.AgentPullSnapshotHandler)
			authorizedRoute.GET("/ws", smartdns.AgentWebSocketHandler)
		}
	}
}
