// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/agent"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/compute"
	"github.com/Rain-kl/Wavelet/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareComputeRoutes(group *gin.RouterGroup) {
	routes := group.Group("/compute", openFlareAdminMiddlewares()...)
	httpx.RegisterCollection(routes, "GET", compute.ListProjectsHandler)
	httpx.RegisterCollection(routes, "POST", compute.CreateProjectHandler)
	routes.GET("/:id/deployments", compute.ListDeploymentsHandler)
	routes.POST("/:id/deployments", compute.UploadDeploymentHandler)
	routes.POST("/:id/prepare", compute.PrepareHandler)
	routes.POST("/:id/activate", compute.ActivateHandler)
	routes.POST("/:id/revoke", compute.RevokeHandler)
}

func registerComputeAgentRoutes(authorized *gin.RouterGroup) {
	routes := authorized.Group("/compute/projects/:project_id/deployments/:deployment_id")
	routes.GET("/package", agent.DownloadComputePackageHandler)
	routes.POST("/claim", agent.ClaimComputePreparationHandler)
	routes.POST("/readiness", agent.ReportComputeReadinessHandler)
}
