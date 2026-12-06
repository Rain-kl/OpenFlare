// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	appcompute "github.com/Rain-kl/OpenFlare/internal/apps/openflare/compute"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareComputeRoutes(group *gin.RouterGroup) {
	routes := group.Group("/compute", openFlareAdminMiddlewares()...)
	httpx.RegisterCollection(routes, "GET", appcompute.ListProjectsHandler)
	httpx.RegisterCollection(routes, "POST", appcompute.CreateProjectHandler)
	routes.GET("/:id", appcompute.GetProjectHandler)
	routes.PATCH("/:id", appcompute.RenameProjectHandler)
	routes.DELETE("/:id", appcompute.DeleteProjectHandler)
	routes.GET("/:id/metrics", appcompute.MetricsHandler)
	routes.GET("/:id/runtime-logs", appcompute.RuntimeLogsHandler)
	routes.GET("/:id/deployments", appcompute.ListDeploymentsHandler)
	routes.GET("/:id/deployments/:deployment_id", appcompute.GetDeploymentHandler)
	routes.POST("/:id/deployments", appcompute.UploadDeploymentHandler)
	routes.POST("/:id/deploy", appcompute.DeployHandler)
	routes.POST("/:id/revoke", appcompute.RevokeHandler)
	routes.POST("/:id/runtime", appcompute.RuntimeHandler)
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
