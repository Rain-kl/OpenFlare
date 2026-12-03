// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/compute"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareComputeRoutes(group *gin.RouterGroup) {
	routes := group.Group("/compute", openFlareAdminMiddlewares()...)
	httpx.RegisterCollection(routes, "GET", compute.ListProjectsHandler)
	httpx.RegisterCollection(routes, "POST", compute.CreateProjectHandler)
	routes.GET("/:id", compute.GetProjectHandler)
	routes.PATCH("/:id", compute.RenameProjectHandler)
	routes.DELETE("/:id", compute.DeleteProjectHandler)
	routes.GET("/:id/metrics", compute.MetricsHandler)
	routes.GET("/:id/runtime-logs", compute.RuntimeLogsHandler)
	routes.GET("/:id/deployments", compute.ListDeploymentsHandler)
	routes.GET("/:id/deployments/:deployment_id", compute.GetDeploymentHandler)
	routes.POST("/:id/deployments", compute.UploadDeploymentHandler)
	routes.POST("/:id/deploy", compute.DeployHandler)
	routes.POST("/:id/revoke", compute.RevokeHandler)
	routes.POST("/:id/runtime", compute.RuntimeHandler)
}

func registerComputeAgentRoutes(group *gin.RouterGroup) {
	routes := group.Group("/compute", agent.ComputeAuth())
	routes.POST("/heartbeat", agent.ComputeHeartbeatHandler)
	routes.GET("/assignments", agent.PullComputeAssignmentsHandler)
	routes.POST("/runtime-logs", agent.ReportComputeRuntimeLogsHandler)
	routes.POST("/relays/negotiate", agent.NegotiateComputeRelaysHandler)
	deployments := routes.Group("/projects/:project_id/deployments/:deployment_id")
	deployments.GET("/package", agent.DownloadComputePackageHandler)
	deployments.POST("/claim", agent.ClaimComputePreparationHandler)
	deployments.POST("/readiness", agent.ReportComputeReadinessHandler)
}
