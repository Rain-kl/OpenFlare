// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"net/http"
	"strconv"
	"time"

	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

type incidentView struct {
	SiteRouteID    uint64    `json:"site_route_id,string"`
	Host           string    `json:"host"`
	RemoteAddr     string    `json:"remote_addr"`
	Region         string    `json:"region"`
	First          time.Time `json:"first"`
	Last           time.Time `json:"last"`
	Until          time.Time `json:"until"`
	Ongoing        bool      `json:"ongoing"`
	Requests       int64     `json:"requests"`
	Blocked        int64     `json:"blocked"`
	DetectionCount int64     `json:"detection_count"`
	Truncated      bool      `json:"detections_truncated"`
}

type incidentPage struct {
	Items      []incidentView `json:"items"`
	Since      time.Time      `json:"since"`
	Until      time.Time      `json:"until"`
	AsOf       time.Time      `json:"as_of"`
	GapSeconds int64          `json:"gap_seconds"`
	Page       int            `json:"page"`
	PageSize   int            `json:"page_size"`
	HasMore    bool           `json:"has_more"`
}

func readIncidentQuery(c *gin.Context, now time.Time) (model.IncidentQuery, error) {
	var q model.IncidentQuery
	if !validRequestPagination(c) {
		return q, newValidationError("invalid incident page")
	}
	q.Page, _ = strconv.Atoi(c.Query("p"))
	q.PageSize, _ = strconv.Atoi(c.Query("page_size"))
	q.PageSize = normalizeAccessLogPageSize(q.PageSize)
	q.State = c.Query("state")
	if q.State != "" && q.State != "ongoing" && q.State != "ended" {
		return q, newValidationError("invalid incident state")
	}
	q.ActiveSince = now.Add(-model.IncidentGap)
	const maxHours = 24
	q.Until = now
	if raw, ok := c.GetQuery("until"); ok {
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil || at.Before(time.Unix(0, 0).Add(maxHours*time.Hour)) || at.After(now) {
			return q, newValidationError("invalid incident cutoff")
		}
		q.Until = at.UTC().Truncate(time.Microsecond)
	}
	hours, err := strconv.Atoi(c.DefaultQuery("hours", "1"))
	if err != nil || hours < 1 || hours > maxHours {
		return q, newValidationError("invalid incident hours")
	}
	q.Since = q.Until.Add(-time.Duration(hours) * time.Hour)
	return q, nil
}

// SecurityIncidentsHandler groups hits clipped to the specified observation window.
// @Summary 按连续安全命中聚合攻击事件
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Param hours query int false "1 至 24 小时，默认 1"
// @Param until query string false "可复用上一页的 UTC 截止时间"
// @Param state query string false "ongoing 或 ended，省略返回全部"
// @Param p query int false "页码，从 0 开始"
// @Param page_size query int false "每页条数，最多 200"
// @Success 200 {object} response.Any{data=incidentPage}
// @Failure 400 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/access-logs/incidents [get]
func SecurityIncidentsHandler(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if _, ok := requestAdmin(c); !ok {
		return
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	q, err := readIncidentQuery(c, now)
	if abortObservabilityError(c, err) {
		return
	}
	rows, more, err := cpobs.SecurityIncidents(c.Request.Context(), q)
	if err != nil {
		response.AbortWithError(c, http.StatusServiceUnavailable, "Incident summary unavailable")
		return
	}
	result := incidentPage{Items: make([]incidentView, 0, len(rows)), Page: q.Page, PageSize: q.PageSize, HasMore: more, Since: q.Since, Until: q.Until, AsOf: now, GapSeconds: int64(model.IncidentGap / time.Second)}
	for _, r := range rows {
		first, last := time.UnixMicro(r.FirstUs).UTC(), time.UnixMicro(r.LastUs).UTC()
		result.Items = append(result.Items, incidentView{SiteRouteID: r.SiteRouteID, Host: r.Host, RemoteAddr: r.RemoteAddr, Region: r.Region, First: first, Last: last,
			Until: last.Add(time.Microsecond), Ongoing: last.After(q.ActiveSince), Requests: r.Requests, Blocked: r.Blocked, DetectionCount: r.DetectionCount, Truncated: r.Truncated != 0})
	}
	c.JSON(http.StatusOK, response.OK(result))
}
