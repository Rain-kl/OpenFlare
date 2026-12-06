// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func browserAPIAuthError(c *gin.Context, err error) {
	browserAdminError(
		err,
		func() { oauthError(c, http.StatusUnauthorized, "login_required") },
		func() { oauthError(c, http.StatusForbidden, "access_denied") },
		func(internalErr error) { oauthInternalError(c, internalErr) },
	)
}

// RegisterBrowser redirects existing connection links to the system settings tab.
func RegisterBrowser(group *gin.RouterGroup) {
	group.GET("/connect", func(c *gin.Context) {
		c.Redirect(http.StatusSeeOther, "/admin/settings?tab=mcp")
	})
}
