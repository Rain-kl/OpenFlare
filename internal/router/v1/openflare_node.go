// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	ofexec "github.com/Rain-kl/OpenFlare/internal/apps/openflare/exec"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/performance"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/ping"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareNodeRoutes(apiGroup *gin.RouterGroup) {
	policies := apiGroup.Group("/performance-policies", openFlareAdminMiddlewares()...)
	httpx.RegisterCollection(policies, "GET", performance.ListHandler)
	httpx.RegisterCollection(policies, "POST", performance.CreateHandler)
	policies.POST("/:id/update", performance.UpdateHandler)
	policies.POST("/:id/assign", performance.AssignHandler)
	policies.POST("/:id/delete", performance.DeleteHandler)

	sites := apiGroup.Group("/site-performance-policies", openFlareAdminMiddlewares()...)
	httpx.RegisterCollection(sites, "GET", performance.SiteListHandler)
	httpx.RegisterCollection(sites, "POST", performance.SiteCreateHandler)
	sites.POST("/:id/update", performance.SiteUpdateHandler)
	sites.POST("/assign", performance.SiteAssignHandler)
	sites.POST("/:id/delete", performance.SiteDeleteHandler)

	nodeRoute := apiGroup.Group("/nodes")
	nodeRoute.Use(openFlareAdminMiddlewares()...)
	{
		nodeRoute.GET("/page", node.ListNodePageHandler)
		nodeRoute.GET("/observability/events", node.StreamFleetObservabilityHandler)
		nodeRoute.GET("/:id", node.GetNodeHandler)
		nodeRoute.GET("/bootstrap-token", node.GetBootstrapTokenHandler)
		nodeRoute.POST("/bootstrap-token/rotate", node.RotateBootstrapTokenHandler)
		httpx.RegisterCollection(nodeRoute, "GET", node.ListNodesHandler)
		httpx.RegisterCollection(nodeRoute, "POST", node.CreateNodeHandler)
		nodeRoute.GET("/:id/agent-release", node.GetAgentReleaseHandler)
		nodeRoute.POST("/:id/update", node.UpdateNodeHandler)
		nodeRoute.PUT("/:id/tunnel-ingress", node.SetTunnelIngressPortHandler)
		nodeRoute.POST("/:id/delete", node.DeleteNodeHandler)
		nodeRoute.POST("/:id/agent-update", node.RequestAgentUpdateHandler)
		nodeRoute.POST("/:id/edge-restart", node.RequestEdgeRestartHandler)
		nodeRoute.POST("/:id/force-sync", node.RequestForceSyncHandler)
		nodeRoute.GET("/:id/certificate-deliveries", node.GetCertificateDeliveriesHandler)
		nodeRoute.POST("/:id/quarantine", node.QuarantineNodeHandler)
		nodeRoute.POST("/:id/unquarantine", node.UnquarantineNodeHandler)
		nodeRoute.GET("/:id/observability", node.GetObservabilityHandler)
		nodeRoute.GET("/:id/observability/events", node.StreamNodeObservabilityHandler)
		nodeRoute.GET("/:id/runtime-logs", node.RuntimeLogsHandler)
		nodeRoute.POST("/:id/observability/cleanup", node.CleanupHealthEventsHandler)
		nodeRoute.GET("/:id/ping-records", ping.GetNodePingRecordsHandler)
	}

	tagRoute := apiGroup.Group("/node-tags")
	tagRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(tagRoute, "GET", node.ListNodeTagsHandler)
		httpx.RegisterCollection(tagRoute, "POST", node.CreateNodeTagHandler)
		tagRoute.POST("/:id/update", node.UpdateNodeTagHandler)
		tagRoute.POST("/:id/delete", node.DeleteNodeTagHandler)
	}

	pingRoute := apiGroup.Group("/ping-tasks")
	pingRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(pingRoute, "GET", ping.ListTasksHandler)
		httpx.RegisterCollection(pingRoute, "POST", ping.CreateTaskHandler)
		pingRoute.POST("/batch-update", ping.BatchUpdateTasksHandler)
		pingRoute.POST("/:id/update", ping.UpdateTaskHandler)
		pingRoute.POST("/delete", ping.BatchDeleteTasksHandler)
		pingRoute.POST("/:id/delete", ping.DeleteTaskHandler)
		pingRoute.POST("/order", ping.ReorderTasksHandler)
	}

	execRoute := apiGroup.Group("/remote-exec")
	execRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(execRoute, "POST", ofexec.ExecuteHandler)
		execRoute.GET("/status", ofexec.StatusHandler)
		execRoute.GET("/tasks", ofexec.ListTasksHandler)
		execRoute.GET("/tasks/:task_id", ofexec.GetTaskHandler)
		execRoute.POST("/tasks/:task_id/delete", ofexec.DeleteTaskHandler)
	}
}
