// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/pow"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/waf"
	"github.com/gin-gonic/gin"
)

func registerOpenFlareSecurityRoutes(apiGroup *gin.RouterGroup) {
	wafRoute := apiGroup.Group("/waf")
	wafRoute.Use(openFlareAdminMiddlewares()...)
	{
		wafRoute.GET("/ip-groups", waf.ListIPGroupsHandler)
		wafRoute.GET("/ip-groups/:id", waf.GetIPGroupHandler)
		wafRoute.POST("/ip-groups", waf.CreateIPGroupHandler)
		wafRoute.POST("/ip-groups/test", waf.TestIPGroupAutoConfigHandler)
		wafRoute.POST("/ip-groups/:id/update", waf.UpdateIPGroupHandler)
		wafRoute.POST("/ip-groups/:id/delete", waf.DeleteIPGroupHandler)
		wafRoute.POST("/ip-groups/:id/sync", waf.SyncIPGroupHandler)

		wafRoute.GET("/attack-events", waf.ListAttackEventsHandler)
		wafRoute.GET("/attack-logs", waf.ListAttackLogsHandler)
		wafRoute.GET("/attack-logs/:id/request", waf.GetAttackLogRequestHandler)
		wafRoute.GET("/attack-groups", waf.ListAttackGroupsHandler)
		wafRoute.POST("/attack-groups", waf.CreateAttackGroupHandler)
		wafRoute.POST("/attack-groups/:id/update", waf.UpdateAttackGroupHandler)
		wafRoute.GET("/request-whitelist", waf.ListRequestWhitelistHandler)
		wafRoute.POST("/request-whitelist", waf.CreateRequestWhitelistHandler)
		wafRoute.POST("/request-whitelist/:id/update", waf.UpdateRequestWhitelistHandler)
		wafRoute.POST("/request-whitelist/:id/delete", waf.DeleteRequestWhitelistHandler)

		wafRoute.GET("/rule-groups", waf.ListRulesHandler)
		wafRoute.GET("/rule-groups/:id", waf.GetRuleHandler)
		wafRoute.GET("/rule-groups/:id/sites", waf.ListRuleGroupSitesHandler)
		wafRoute.POST("/rule-groups/:id/sites/remove", waf.RemoveRuleGroupSitesHandler)
		wafRoute.POST("/rule-groups", waf.CreateRuleHandler)
		wafRoute.POST("/rule-groups/:id/meta", waf.UpdateRuleMetaHandler)
		wafRoute.POST("/rule-groups/:id/graph", waf.SaveRuleGraphHandler)
		wafRoute.POST("/rule-groups/:id/delete", waf.DeleteRuleHandler)

		wafRoute.GET("/sites/:route_id/rule-groups", waf.GetSiteRuleGroupsHandler)
		wafRoute.POST("/sites/:route_id/rule-groups", waf.ReplaceSiteRuleGroupsHandler)
	}

	powRoute := apiGroup.Group("/pow")
	powRoute.Use(openFlareAdminMiddlewares()...)
	powRoute.GET("/policies", pow.ListPoliciesHandler)
	powRoute.PUT("/policies/:id", pow.SavePolicyHandler)
}
