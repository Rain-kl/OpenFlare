// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/nettools"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/topology"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareNetworkToolsRoutes(apiGroup *gin.RouterGroup) {
	toolsRoute := apiGroup.Group("/network-tools")
	toolsRoute.Use(openFlareAdminMiddlewares()...)
	{
		toolsRoute.POST("/ping", nettools.DispatchPingHandler)
		toolsRoute.GET("/topology", topology.ReadHandler)
		toolsRoute.GET("/topology/events", topology.StreamHandler)
		toolsRoute.POST("/compute-probes", nettools.DispatchComputeProbeHandler)
		toolsRoute.POST("/traceroute", nettools.DispatchTracerouteHandler)
		toolsRoute.GET("/tasks/:task_id", nettools.GetTaskHandler)
		toolsRoute.GET("/tasks/:task_id/events", nettools.TaskEventsHandler)
		toolsRoute.GET("/traceroute/history", nettools.ListTracerouteHistoryHandler)
		toolsRoute.POST("/dns", nettools.QueryDNSHandler)
		toolsRoute.GET("/lookup/ip", nettools.LookupIPHandler)
		toolsRoute.GET("/lookup/asn/:asn", nettools.LookupASNHandler)
		toolsRoute.GET("/lookup/asn/:asn/prefixes", nettools.ListASNPrefixesHandler)
		toolsRoute.GET("/lookup/asn/:asn/upstream-graph", nettools.GetASNUpstreamGraphHandler)

		qualityRoute := toolsRoute.Group("")
		qualityRoute.Use(nettools.RequireNetworkQualityEnabledMiddleware())
		{
			qualityRoute.POST("/as-path", nettools.TraceASPathHandler)
			qualityRoute.GET("/quality-matrix", nettools.ListQualityMatrixHandler)
			qualityRoute.POST("/quality-matrix/predict", nettools.PredictQualityMatrixHandler)
			qualityRoute.GET("/probe-targets", nettools.ListProbeTargetsHandler)
			qualityRoute.POST("/probe-targets", nettools.CreateProbeTargetHandler)
			qualityRoute.PUT("/probe-targets/:id", nettools.UpdateProbeTargetHandler)
			qualityRoute.DELETE("/probe-targets/:id", nettools.DeleteProbeTargetHandler)
			qualityRoute.GET("/netintel/status", nettools.GetNetIntelStatusHandler)
			qualityRoute.POST("/netintel/sync", nettools.TriggerNetIntelSyncHandler)
		}
	}
}
