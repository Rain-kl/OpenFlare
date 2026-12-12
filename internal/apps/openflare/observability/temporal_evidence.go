// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"encoding/hex"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

type temporalView struct {
	EvidenceID  string    `json:"evidence_id"`
	Scenario    string    `json:"scenario"`
	Version     string    `json:"scenario_version"`
	Host        string    `json:"host"`
	SiteRouteID uint64    `json:"site_route_id,string"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	Available   time.Time `json:"available_at"`
	Count       int32     `json:"event_count"`
	RequestIDs  []string  `json:"request_ids"`
}

type temporalPage struct {
	Since   time.Time      `json:"since"`
	Until   time.Time      `json:"until"`
	Items   []temporalView `json:"items"`
	HasMore bool           `json:"has_more"`
}

func temporalWindow(c *gin.Context, q *m.TemporalQuery) error {
	const maxWindow = 31 * 24 * time.Hour
	now := time.Now().UTC().Truncate(time.Microsecond)
	parse := func(name string, fallback time.Time) time.Time {
		raw, ok := c.GetQuery(name)
		if !ok {
			return fallback
		}
		v, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return time.Time{}
		}
		return v.UTC().Truncate(time.Microsecond)
	}
	q.Until = parse("until", now)
	q.Since = parse("since", q.Until.Add(-maxWindow))
	if q.Since.Unix() <= 0 || q.Until.After(now) || !q.Since.Before(q.Until) || q.Until.Sub(q.Since) > maxWindow {
		return newValidationError("invalid temporal window")
	}
	if c.Query("before") != "" || c.Query("before_id") != "" {
		q.Before = parse("before", time.Time{})
		q.BeforeID = c.Query("before_id")
		const idSize = 64
		if q.Before.Before(q.Since) || !q.Before.Before(q.Until) || len(q.BeforeID) != idSize || q.BeforeID != strings.ToLower(q.BeforeID) {
			return newValidationError("invalid temporal cursor")
		}
		if _, err := hex.DecodeString(q.BeforeID); err != nil {
			return newValidationError("invalid temporal cursor")
		}
	}
	return nil
}

func readTemporal(c *gin.Context) (m.TemporalQuery, error) {
	var q m.TemporalQuery
	ip, err := netip.ParseAddr(c.Query("remote_addr"))
	if err != nil || ip.Zone() != "" {
		return q, newValidationError("one IP address required")
	}
	q.RemoteAddr = ip.Unmap().String()
	q.RequestID = c.Query("request_id")
	if c.Request.URL.Query().Has("request_id") && !protocol.ValidLogID(q.RequestID) {
		return q, newValidationError("invalid request_id")
	}
	if c.Request.URL.Query().Has("site_route_id") || c.Request.URL.Query().Has("exact_host") || q.RequestID != "" {
		const maxHost = 253
		q.SiteRouteID, err = strconv.ParseUint(c.Query("site_route_id"), 10, 63)
		q.Host = strings.TrimSuffix(strings.ToLower(c.Query("exact_host")), ".")
		if err != nil || q.SiteRouteID == 0 || q.Host == "" || len(q.Host) > maxHost || strings.TrimSpace(q.Host) != q.Host {
			return q, newValidationError("invalid site and host")
		}
	}
	err = temporalWindow(c, &q)
	return q, err
}

// TemporalEvidenceHandler returns observations independently of WAF actions.
// @Summary 查询单个来源的时序检测线索
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Param remote_addr query string true "单个来源 IP"
// @Param since query string false "触发时间下界，默认截止前 31 天"
// @Param until query string false "触发时间和首次可用时间的截止时刻，默认当前"
// @Param site_route_id query string false "站点 ID，与 exact_host 一起使用"
// @Param exact_host query string false "站点主机名"
// @Param request_id query string false "关联请求 ID，需要同时指定站点和主机名"
// @Param before query string false "上一页最后一条记录的 end"
// @Param before_id query string false "上一页最后一条记录的 evidence_id"
// @Success 200 {object} response.Any{data=temporalPage}
// @Failure 400 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/access-logs/temporal-evidence [get]
func TemporalEvidenceHandler(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if _, ok := requestAdmin(c); !ok {
		return
	}
	q, err := readTemporal(c)
	if abortObservabilityError(c, err) {
		return
	}
	rows, more, err := cpobs.TemporalObservations(c.Request.Context(), q)
	if err != nil {
		logger.ErrorF(c.Request.Context(), "[Observability] temporal evidence read: %v", err)
		response.AbortWithError(c, http.StatusServiceUnavailable, "temporal evidence unavailable")
		return
	}
	page := temporalPage{Since: q.Since, Until: q.Until, HasMore: more, Items: make([]temporalView, 0, len(rows))}
	for _, r := range rows {
		page.Items = append(page.Items, temporalView{
			EvidenceID: r.EvidenceID, Scenario: r.Scenario, Version: r.ScenarioVersion, Host: r.Host, SiteRouteID: r.SiteRouteID,
			Start: time.UnixMicro(r.StartedAtUnixUs).UTC(), End: r.LoggedAt.UTC(), Available: time.UnixMicro(r.AvailableAtUnixUs).UTC(),
			Count: r.EventCount, RequestIDs: strings.Split(r.RequestIDs, ","),
		})
	}
	c.JSON(http.StatusOK, response.OK(page))
}
