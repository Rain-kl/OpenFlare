// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/orchestrator"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareComputeRoutes(group *gin.RouterGroup) {
	routes := group.Group("/compute", openFlareAdminMiddlewares()...)
	httpx.RegisterCollection(routes, "GET", cpcompute.ListProjectsHandler)
	httpx.RegisterCollection(routes, "POST", cpcompute.CreateProjectHandler)
	routes.GET("/:id", cpcompute.GetProjectHandler)
	routes.PATCH("/:id", cpcompute.RenameProjectHandler)
	routes.DELETE("/:id", orchestrator.DeleteComputeProjectHandler)
	routes.GET("/:id/metrics", cpcompute.MetricsHandler)
	routes.GET("/:id/runtime-logs", cpcompute.RuntimeLogsHandler)
	routes.GET("/:id/deployments", cpcompute.ListDeploymentsHandler)
	routes.GET("/:id/deployments/:deployment_id", cpcompute.GetDeploymentHandler)
	routes.POST("/:id/deployments", cpcompute.UploadDeploymentHandler)
	routes.POST("/:id/deploy", cpcompute.DeployHandler)
	routes.POST("/:id/revoke", cpcompute.RevokeHandler)
	routes.POST("/:id/runtime", cpcompute.RuntimeHandler)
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
