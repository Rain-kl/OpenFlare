// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	cf "github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareCloudflareRoutes(apiGroup *gin.RouterGroup) {
	route := apiGroup.Group("/cloudflare")
	route.Use(openFlareAdminMiddlewares()...)
	route.GET("/connection", cf.GetConnectionHandler)
	route.PUT("/connection", cf.SaveConnectionHandler)
	route.POST("/connection/verify", cf.VerifyConnectionHandler)
	route.POST("/connection/clear", cf.ClearConnectionHandler)
	route.GET("/overview", cf.OverviewHandler)
	route.GET("/domains/available", cf.ListAvailableDomainsHandler)
	groups := route.Group("/groups")
	httpx.RegisterCollection(groups, "GET", cf.ListGroupsHandler)
	httpx.RegisterCollection(groups, "POST", cf.CreateGroupHandler)
	route.GET("/groups/:id", cf.GetGroupHandler)
	route.POST("/groups/:id/update", cf.UpdateGroupHandler)
	route.POST("/groups/:id/delete", cf.DeleteGroupHandler)
	route.POST("/groups/:id/sync", cf.SyncGroupHandler)
	route.GET("/groups/:id/members", cf.ListMembersHandler)
	route.POST("/groups/:id/members", cf.CreateMemberHandler)
	route.POST("/groups/:id/members/:memberId/update", cf.UpdateMemberHandler)
	route.POST("/groups/:id/members/:memberId/move", cf.MoveMemberHandler)
	route.POST("/groups/:id/members/:memberId/remove", cf.RemoveMemberHandler)
	route.POST("/groups/:id/members/:memberId/sync", cf.SyncMemberHandler)
	route.POST("/groups/:id/members/batch-move", cf.BatchMoveMembersHandler)
	route.POST("/groups/:id/members/batch-remove", cf.BatchRemoveMembersHandler)
	route.POST("/groups/:id/members/batch-proxy", cf.BatchEnableProxyHandler)
}
