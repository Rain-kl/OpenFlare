// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package root

import (
	"net"

	_ "github.com/Rain-kl/OpenFlare/api/swagger" // Swagger documentation generation setup
	"github.com/Rain-kl/OpenFlare/internal/apps/admin"
	publicconfig "github.com/Rain-kl/OpenFlare/internal/apps/config"
	"github.com/Rain-kl/OpenFlare/internal/apps/health"
	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

// RegisterDefaultRootRoutes registers default routes that belong to the root path.
func RegisterDefaultRootRoutes(r *gin.Engine) {
	// 1. Serve files by ID
	r.GET("/f/:id", upload.ServeFileByID)

	// 2. Dynamic robots.txt serving
	r.GET("/robots.txt", publicconfig.GetRobotsTXT)

	// 3. Swagger routes (Non-production only)
	if !config.Config.App.IsProduction() {
		r.GET(config.Config.App.APIPrefix+"/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	}

	// 4. Health & readiness probes and protected runtime metrics
	r.GET(config.Config.App.APIPrefix+"/health", health.Health)
	r.GET("/readyz", health.Readyz)
	r.GET(config.Config.App.APIPrefix+"/readyz", health.Readyz)
	r.GET("/metrics", metricsAccessMiddleware(), health.Metrics)
}

func metricsAccessMiddleware() gin.HandlerFunc {
	loginRequired := oauth.LoginRequired()
	adminRequired := admin.LoginAdminRequired()
	return func(c *gin.Context) {
		if isLoopbackRemoteAddr(c.Request.RemoteAddr) {
			c.Next()
			return
		}
		loginRequired(c)
		if c.IsAborted() {
			return
		}
		adminRequired(c)
	}
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	host := remoteAddr
	if splitHost, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = splitHost
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
