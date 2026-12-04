// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlarePagesRoutes(apiGroup *gin.RouterGroup) {
	pagesRoute := apiGroup.Group("/pages")
	pagesRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(pagesRoute, "GET", pages.ListProjectsHandler)
		pagesRoute.GET("/:id", pages.GetProjectHandler)
		httpx.RegisterCollection(pagesRoute, "POST", pages.CreateProjectHandler)
		pagesRoute.POST("/:id/update", pages.UpdateProjectHandler)
		pagesRoute.POST("/:id/delete", pages.DeleteProjectHandler(site.CountRoutesByPagesProject))
		pagesRoute.GET("/:id/source", pages.GetSourceHandler)
		pagesRoute.POST("/:id/source/update", pages.UpdateSourceHandler)
		pagesRoute.POST("/:id/source/delete", pages.DeleteSourceHandler)
		pagesRoute.POST("/:id/source/check", pages.CheckSourceHandler)
		pagesRoute.POST("/:id/source/sync", pages.SyncSourceHandler)
		pagesRoute.GET("/:id/deployments", pages.ListDeploymentsHandler)
		pagesRoute.POST("/:id/deployments/upload", pages.UploadDeploymentHandler)
		pagesRoute.POST("/:id/deployments/upload-from-url", pages.UploadDeploymentFromURLHandler)
		pagesRoute.POST("/:id/deployments/:deployment_id/activate", pages.ActivateDeploymentHandler)
		pagesRoute.POST("/:id/deployments/:deployment_id/delete", pages.DeleteDeploymentHandler)
		pagesRoute.GET("/deployments/:deployment_id/files", pages.ListDeploymentFilesHandler)
	}
}
