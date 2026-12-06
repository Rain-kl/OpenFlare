// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	apppages "github.com/Rain-kl/OpenFlare/internal/apps/openflare/pages"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlarePagesRoutes(apiGroup *gin.RouterGroup) {
	pagesRoute := apiGroup.Group("/pages")
	pagesRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(pagesRoute, "GET", apppages.ListProjectsHandler)
		pagesRoute.GET("/:id", apppages.GetProjectHandler)
		httpx.RegisterCollection(pagesRoute, "POST", apppages.CreateProjectHandler)
		pagesRoute.POST("/:id/update", apppages.UpdateProjectHandler)
		pagesRoute.POST("/:id/delete", apppages.DeleteProjectHandler(site.CountRoutesByPagesProject))
		pagesRoute.GET("/:id/source", apppages.GetSourceHandler)
		pagesRoute.POST("/:id/source/update", apppages.UpdateSourceHandler)
		pagesRoute.POST("/:id/source/delete", apppages.DeleteSourceHandler)
		pagesRoute.POST("/:id/source/check", apppages.CheckSourceHandler)
		pagesRoute.POST("/:id/source/sync", apppages.SyncSourceHandler)
		pagesRoute.GET("/:id/deployments", apppages.ListDeploymentsHandler)
		pagesRoute.POST("/:id/deployments/upload", apppages.UploadDeploymentHandler)
		pagesRoute.POST("/:id/deployments/upload-from-url", apppages.UploadDeploymentFromURLHandler)
		pagesRoute.POST("/:id/deployments/:deployment_id/activate", apppages.ActivateDeploymentHandler)
		pagesRoute.POST("/:id/deployments/:deployment_id/delete", apppages.DeleteDeploymentHandler)
		pagesRoute.GET("/deployments/:deployment_id/files", apppages.ListDeploymentFilesHandler)
	}
}
