// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/geoip/iputil"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

type ipProfileView struct {
	AccessLogIPSummaryView
	Groups     []cpsecurity.IPGroupTag `json:"groups,omitempty"`
	Assessment cpobs.IPAssessment      `json:"assessment"`
}
type ipProfilePage struct {
	Items    []ipProfileView `json:"items"`
	Since    time.Time       `json:"since"`
	Until    time.Time       `json:"until"`
	TotalIP  int64           `json:"total_ip"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
	HasMore  bool            `json:"has_more"`
}

func readProfileQuery(c *gin.Context) (model.OpenFlareAccessLogQuery, error) {
	var q model.OpenFlareAccessLogQuery
	if !validRequestPagination(c) {
		return q, newValidationError("invalid profile page")
	}
	q.Page, _ = strconv.Atoi(c.Query("p"))
	q.PageSize, _ = strconv.Atoi(c.Query("page_size"))
	q.PageSize = normalizeAccessLogPageSize(q.PageSize)
	if raw, ok := c.GetQuery("remote_addr"); ok {
		p, err := iputil.ParseAddressRange(raw)
		if err != nil {
			return q, newValidationError("invalid IP address or CIDR")
		}
		q.RemoteAddrRange = &p
	}
	q.WAFAction = c.Query("waf_action")
	switch q.WAFAction {
	case "", "all", "observed", "blocked":
	default:
		return q, newValidationError("invalid action")
	}
	const maxHours = 30 * 24
	hours, err := strconv.Atoi(c.DefaultQuery("hours", "24"))
	if err != nil || hours < 1 || hours > maxHours {
		return q, newValidationError("invalid profile hours")
	}
	q.Until = time.Now().UTC().Truncate(time.Microsecond)
	if raw, ok := c.GetQuery("until"); ok {
		at, e := time.Parse(time.RFC3339Nano, raw)
		if e != nil || at.After(q.Until) || at.Before(time.Unix(0, 0).Add(maxHours*time.Hour)) {
			return q, newValidationError("invalid profile cutoff")
		}
		q.Until = at.UTC().Truncate(time.Microsecond)
	}
	q.Since = q.Until.Add(-time.Duration(hours) * time.Hour)
	q.SortBy = "total_requests"
	q.SortOrder = "desc"
	return q, nil
}

type reviewReader struct{}

func (reviewReader) Assessments(ctx context.Context, ips []netip.Addr, asOf time.Time) (map[netip.Addr]cpobs.IPAssessment, error) {
	reviews, err := cpsecurity.ReadReviews(ctx, ips, asOf)
	if err != nil {
		logger.ErrorF(ctx, "[Observability] read IP assessments: %v", err)
		return nil, err
	}
	out := make(map[netip.Addr]cpobs.IPAssessment, len(reviews))
	for ip, r := range reviews {
		if r.Eligible == 0 {
			out[ip] = cpobs.IPAssessment{Status: "insufficient", WindowTruncated: r.WindowTruncated}
			continue
		}
		var signals []cpobs.AssessmentSignal
		if len(r.Signals) > 0 {
			signals = make([]cpobs.AssessmentSignal, len(r.Signals))
			for i, sig := range r.Signals {
				signals[i] = cpobs.AssessmentSignal{
					Category: sig.Category,
					Taxonomy: sig.Taxonomy,
					Points:   sig.Points,
					Episodes: sig.Episodes,
					Events:   sig.Events,
					Targets:  sig.Targets,
					LastSeen: sig.LastSeen,
				}
			}
		}
		coverage := float64(r.Eligible) / float64(r.Observed)
		out[ip] = cpobs.IPAssessment{
			Status:          "scored",
			WindowTruncated: r.WindowTruncated,
			MixedTraffic:    r.MixedTraffic,
			Signals:         signals,
			Score:           &r.Score,
			Confidence:      &coverage,
			ModelVersion:    r.ModelVersion,
			AssessedAt:      &r.AssessedAt,
			Episodes:        &r.Episodes,
			Eligible:        r.Eligible,
			Observed:        r.Observed,
		}
	}
	return out, nil
}

// IPProfilesHandler returns observed addresses and the latest review available at the cutoff.
// @Summary 查询 IP 访问画像、当前分组与评分状态
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Param remote_addr query string false "IP 地址或 CIDR"
// @Param waf_action query string false "all、observed、blocked，省略时统计全部请求"
// @Param hours query int false "1 至 720 小时，默认 24"
// @Param until query string false "上一页返回的截止时间"
// @Param p query int false "页码，从 0 开始"
// @Param page_size query int false "每页条数，最多 200"
// @Success 200 {object} response.Any{data=ipProfilePage}
// @Failure 400 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/access-logs/ip-profiles [get]
func IPProfilesHandler(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if _, ok := requestAdmin(c); !ok {
		return
	}
	q, err := readProfileQuery(c)
	if abortObservabilityError(c, err) {
		return
	}
	const timeout = 8 * time.Second
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()
	rows, total, err := cpobs.IPProfiles(ctx, q, reviewReader{})
	if err != nil {
		logger.ErrorF(ctx, "[Observability] read IP profiles: %v", err)
		response.AbortWithError(c, http.StatusServiceUnavailable, "IP profiles unavailable")
		return
	}
	addresses := make([]string, len(rows))
	for i, row := range rows {
		addresses[i] = row.Summary.RemoteAddr
	}
	tags, err := cpsecurity.IPGroupTags(ctx, addresses)
	if err != nil {
		logger.ErrorF(ctx, "[Observability] resolve IP group tags: %v", err)
		response.AbortWithError(c, http.StatusServiceUnavailable, "IP profiles unavailable")
		return
	}
	out := ipProfilePage{Items: make([]ipProfileView, 0, len(rows)), Since: q.Since, Until: q.Until, TotalIP: total, Page: q.Page, PageSize: q.PageSize, HasMore: int64((q.Page+1)*q.PageSize) < total}
	for i, row := range rows {
		r := row.Summary
		out.Items = append(out.Items, ipProfileView{AccessLogIPSummaryView: AccessLogIPSummaryView{
			RemoteAddr: r.RemoteAddr, Region: r.Region, TotalRequests: r.TotalRequests, Success2xxCount: r.Success2xxCount,
			SuccessRatio: r.SuccessRatio, BytesReceived: r.BytesReceived, BytesSent: r.BytesSent, LastSeenAt: time.Unix(r.LastSeenEpoch, 0).UTC()}, Assessment: row.Assessment, Groups: tags[i]})
	}
	c.JSON(http.StatusOK, response.OK(out))
}
