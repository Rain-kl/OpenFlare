// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	siteBrowserCookie         = "__Host-openflare_site_state"
	maxSiteTicketRequestBytes = 2048
)

// StartSiteAuth redirects a signed Edge request to the rule's OIDC source.
// @Summary 发起站点 OIDC 认证
// @Tags site-auth
// @Param route_id query int true "规则 ID"
// @Param host query string true "站点域名"
// @Param challenge query string true "浏览器验证摘要"
// @Param ts query int true "签发时间（Unix 秒）"
// @Param sig query string true "站点请求签名"
// @Param next query string true "站内返回路径"
// @Success 303 "跳转至 OIDC 认证源"
// @Failure 400 {object} response.Any "请求无效或认证源不可用"
// @Failure 403 {object} response.Any "站点认证请求被拒绝"
// @Failure 429 {object} response.Any "认证请求过于频繁"
// @Failure 500 {object} response.Any "认证服务不可用"
// @Router /api/v1/site-auth/start [get]
func StartSiteAuth(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	var req siteAuthStart
	if err := c.ShouldBindQuery(&req); err != nil {
		response.AbortBadRequest(c, errOAuthInvalidRequest)
		return
	}
	browser, err := c.Cookie(siteBrowserCookie)
	if err != nil || len(browser) != 36 {
		browser = uuid.NewString()
	}
	target, err := startSiteAuth(c.Request.Context(), req, browser)
	if err != nil {
		abortOAuthError(c, err)
		return
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(siteBrowserCookie, browser, int(OAuthStateCacheKeyExpiration.Seconds()), "/", "", true, true)
	c.Redirect(http.StatusSeeOther, target)
}

// SiteAuthCallback handles only site access, without creating a platform session.
// @Summary 校验站点身份并返回一次性票据
// @Tags site-auth
// @Param state query string true "OIDC 状态"
// @Param code query string true "OIDC 授权码"
// @Success 303 "携带一次性票据返回受保护站点"
// @Failure 400 {object} response.Any "授权状态无效或已过期"
// @Failure 403 {object} response.Any "无权访问该站点"
// @Failure 500 {object} response.Any "认证服务不可用"
// @Router /api/v1/site-auth/callback [get]
func SiteAuthCallback(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	browser, _ := c.Cookie(siteBrowserCookie)
	target, err := completeSiteAuth(c.Request.Context(), c.Query("state"), c.Query("code"), browser)
	if err != nil {
		abortOAuthError(c, err)
		return
	}
	c.Redirect(http.StatusSeeOther, target)
}

// SiteTicketResult contains only the original same-site return path.
type SiteTicketResult struct {
	Next string `json:"next"`
}

// RedeemSiteTicket consumes a ticket from the authenticated Edge node.
// @Summary 兑换一次性站点访问票据
// @Tags site-auth
// @Accept json
// @Produce json
// @Param request body oauth.SiteTicketRequest true "票据及站点和浏览器凭据"
// @Success 200 {object} response.Any{data=oauth.SiteTicketResult} "站内返回路径"
// @Failure 400 {object} response.Any "请求参数无效"
// @Failure 403 {object} response.Any "凭据无效或已过期"
// @Failure 500 {object} response.Any "认证服务不可用"
// @Router /api/v1/site-auth/redeem [post]
func RedeemSiteTicket(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxSiteTicketRequestBytes)
	var req SiteTicketRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, errOAuthInvalidRequest)
		return
	}
	next, err := redeemSiteTicket(c.Request.Context(), req)
	if err != nil {
		abortOAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(SiteTicketResult{Next: next}))
}
