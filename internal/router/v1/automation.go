// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package v1

import (
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/automation"
	"github.com/gin-gonic/gin"
)

func registerAutomationRoutes(apiV1Router *gin.RouterGroup) {
	automation.RegisterAPI(apiV1Router.Group("/automation"))
}
