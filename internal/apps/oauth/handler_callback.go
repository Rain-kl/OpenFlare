// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

// Callback OAuth 回调处理
// @Summary OAuth 回调处理
// @Description 接收前端传回的 state 和 code，完成 OAuth/OIDC 认证并建立会话。支持登录（login）和账号绑定（bind）两种场景。
// @Tags oauth
// @Accept json
// @Produce json
// @Param request body oauth.CallbackRequest true "回调请求参数"
// @Success 200 {object} response.Any{data=oauth.OAuthCallbackResult} "登录或绑定成功"
// @Failure 400 {object} response.Any "state 无效、参数错误或认证源错误"
// @Failure 401 {object} response.Any "绑定场景未登录"
// @Failure 500 {object} response.Any "OAuth 认证失败或内部错误"
// @Router /api/v1/oauth/callback [post]
func Callback(c *gin.Context) {
	var req CallbackRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, errOAuthInvalidRequest)
		return
	}

	ctx := c.Request.Context()
	session := sessions.Default(c)
	currentUserID := GetUserIDFromSession(session)
	sessionToken, _ := session.Get(SessionTokenKey).(string)

	outcome, err := processOAuthCallback(ctx, req, currentUserID, sessionToken)
	if err != nil {
		abortOAuthError(c, err)
		return
	}

	if outcome.LoggedInUser != nil {
		user := outcome.LoggedInUser
		if err := SetLoginSession(ctx, c, user); err != nil {
			logger.ErrorF(ctx, "[OAuth] Failed to persist login session for user %d: %v", user.ID, err)
			response.AbortInternal(c, errOAuthSessionSaveFailed)
			return
		}
		SetCachedUser(ctx, user.ID, user)
		logger.InfoF(ctx, "[LoginAudit] successful OAuth login via source: %s, external ID: %s, user: %s, ID: %d, IP: %s",
			outcome.SourceName, outcome.ExternalSub, user.Username, user.ID, c.ClientIP())
		listener.EmitAdminLoggedIn(ctx, identity.AdminRef(user), c.ClientIP())
	}

	c.JSON(http.StatusOK, response.OK(outcome.Result))
}
