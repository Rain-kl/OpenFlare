// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

func requestAdmin(c *gin.Context) (uint64, bool) {
	id, ok := oauth.CurrentUserID(c)
	if !ok || (config.Config != nil && config.Config.DemoMode) {
		response.AbortNotFound(c, "Request detail unavailable")
		return 0, false
	}
	ctx := db.WithPrimaryReads(c.Request.Context())
	user, err := identity.GetActiveUserByID(ctx, id)
	if err != nil || !user.IsAdmin {
		response.AbortNotFound(c, "Request detail unavailable")
		return 0, false
	}
	return id, true
}

// Keep storage identity, retention metadata and any future internal attributes private.
type requestDetailView struct {
	Headers          []analytics.ProjectedHeader `json:"headers"`
	HeadersTruncated bool                        `json:"headers_truncated"`
	BodyState        string                      `json:"body_state" enums:"absent,not_observed,over_limit,withheld,projected"`
	Body             *string                     `json:"body" extensions:"x-nullable"`
}

// GetRequestDetailHandler returns an independently audited short-lived projection.
// @Summary 查看请求头与正文的受控详情
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Param request_id path string true "32 位小写十六进制请求 ID"
// @Success 200 {object} response.Any{data=requestDetailView}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 410 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/access-logs/{request_id}/detail [get]
func GetRequestDetailHandler(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	id, ok := requestAdmin(c)
	if !ok {
		return
	}
	ctx := db.WithPrimaryReads(c.Request.Context())
	detail, status := cpobs.InspectRequestDetail(ctx, id, c.ClientIP(), c.Param("request_id"))
	switch status {
	case http.StatusOK:
		c.JSON(http.StatusOK, response.OK(requestDetailView{
			Headers: detail.Headers, HeadersTruncated: detail.HeadersTruncated, BodyState: detail.BodyState, Body: detail.Body,
		}))
	case http.StatusBadRequest:
		response.AbortBadRequest(c, "Invalid request ID")
	case http.StatusGone:
		response.AbortWithError(c, http.StatusGone, "Request detail expired")
	case http.StatusServiceUnavailable:
		response.AbortWithError(c, http.StatusServiceUnavailable, "Request detail temporarily unavailable")
	default:
		response.AbortNotFound(c, "Request detail unavailable")
	}
}
