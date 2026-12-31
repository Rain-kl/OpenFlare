// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	"context"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin"
	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/apply_log"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/dashboard"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/logwriter"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/observability"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/option"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

// OpenFlareV1BasePath is the OpenFlare console API prefix under /api/v1.
const OpenFlareV1BasePath = "/api/v1/d"

func openFlareAdminMiddlewares() []gin.HandlerFunc {
	return []gin.HandlerFunc{oauth.LoginRequired(), admin.LoginAdminRequired()}
}

func wakeAfterWrite(c *gin.Context) {
	c.Next()
	if c.IsAborted() {
		return
	}
	switch c.Request.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		if c.Writer.Status() >= http.StatusOK && c.Writer.Status() < http.StatusMultipleChoices {
			publication.RequestRefresh()
		}
	}
}

func registerOpenFlareConsoleRoutes(apiV1Router *gin.RouterGroup) {
	group := apiV1Router.Group("/d", wakeAfterWrite)
	registerOpenFlareSystemRoutes(group)
	registerOpenFlareTrafficRoutes(group)
	registerOpenFlareNodeRoutes(group)
	registerOpenFlareTunnelConsoleRoutes(group)
	registerOpenFlareSecurityRoutes(group)
	registerOpenFlareTLSRoutes(group)
	registerOpenFlareCloudflareRoutes(group)
	registerOpenFlareSmartDNSRoutes(group)
	registerOpenFlarePagesRoutes(group)
	registerOpenFlareComputeRoutes(group)
	registerOpenFlareNetworkToolsRoutes(group)
}

func registerOpenFlareSystemRoutes(apiGroup *gin.RouterGroup) {
	apiGroup.GET("/status", option.GetStatusHandler)

	optionRoute := apiGroup.Group("/option")
	optionRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(optionRoute, "GET", option.ListOptionsHandler)
		optionRoute.POST("/update", option.UpdateOptionHandler)
		optionRoute.POST("/update-batch", option.UpdateOptionsBatchHandler)
		optionRoute.POST("/geoip/lookup", option.LookupGeoIPHandler)
	}

	uptimeKumaRoute := apiGroup.Group("/uptimekuma")
	uptimeKumaRoute.Use(openFlareAdminMiddlewares()...)
	{
		uptimeKumaRoute.POST("/sync", option.SyncUptimeKumaHandler)
	}

	dashboardRoute := apiGroup.Group("/dashboard")
	dashboardRoute.Use(openFlareAdminMiddlewares()...)
	{
		dashboardRoute.GET("/overview", dashboard.GetOverviewHandler)
		dashboardRoute.GET("/overview/events", dashboard.StreamOverviewHandler)
	}

	applyLogRoute := apiGroup.Group("/apply-logs")
	applyLogRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(applyLogRoute, "GET", apply_log.GetApplyLogs)
		applyLogRoute.POST("/cleanup", apply_log.CleanupApplyLogs)
	}

	accessLogRoute := apiGroup.Group("/access-logs")
	accessLogRoute.Use(openFlareAdminMiddlewares()...)
	{
		httpx.RegisterCollection(accessLogRoute, "GET", observability.GetAccessLogsHandler)
		accessLogRoute.GET("/overview", observability.GetAccessLogOverviewHandler)
		accessLogRoute.GET("/cache-analytics", observability.GetCacheAnalyticsHandler)
		accessLogRoute.GET("/:request_id/detail", oauth.DisallowTokenAuth(), observability.GetRequestDetailHandler)
		accessLogRoute.GET("/intelligence", oauth.DisallowTokenAuth(), observability.IntelligenceHandler(logwriter.DetectorRunning, func(ctx context.Context) bool {
			return task.HasActiveWorkers(ctx, task.QueueDefault)
		}))
		accessLogRoute.GET("/intelligence/trend", oauth.DisallowTokenAuth(), observability.AssessmentTrendHandler)
		accessLogRoute.POST("/intelligence/replay", oauth.DisallowTokenAuth(), observability.ReplayIntelligenceHandler)
		accessLogRoute.POST("/intelligence/pause", oauth.DisallowTokenAuth(), observability.PauseIntelligenceHandler)
		accessLogRoute.POST("/intelligence/start", oauth.DisallowTokenAuth(), observability.StartIntelligenceHandler)
		accessLogRoute.GET("/ip-profiles", oauth.DisallowTokenAuth(), observability.IPProfilesHandler)
		accessLogRoute.GET("/ip-profiles/stats", oauth.DisallowTokenAuth(), observability.IPProfileStatsHandler)
		accessLogRoute.GET("/temporal-evidence", oauth.DisallowTokenAuth(), observability.TemporalEvidenceHandler)
		accessLogRoute.GET("/site-posture", oauth.DisallowTokenAuth(), observability.SitePostureHandler)
		accessLogRoute.GET("/incidents", oauth.DisallowTokenAuth(), observability.SecurityIncidentsHandler)
		accessLogRoute.GET("/requests", oauth.DisallowTokenAuth(), observability.SearchRequestsHandler)
		accessLogRoute.GET("/folds", observability.GetFoldedAccessLogsHandler)
		accessLogRoute.GET("/folds/ip-summary", observability.GetFoldedAccessLogIPsHandler)
		accessLogRoute.GET("/ip-summary", observability.GetAccessLogIPSummariesHandler)
		accessLogRoute.GET("/ip-summary/trend", observability.GetAccessLogIPTrendHandler)
		accessLogRoute.GET("/ip-summary/analysis", observability.GetAccessLogIPAnalysisHandler)
		accessLogRoute.POST("/cleanup", observability.CleanupAccessLogsHandler)
	}
}
