// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"net/http"
	"strings"
	"time"

	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

type profileRank struct {
	Value    string `json:"value"`
	Requests int64  `json:"requests"`
}

type profileStats struct {
	RemoteAddr    string              `json:"remote_addr"`
	Since         time.Time           `json:"since"`
	Until         time.Time           `json:"until"`
	Requests      int64               `json:"requests"`
	ServerErrors  int64               `json:"server_errors"`
	BytesIn       int64               `json:"bytes_in"`
	BytesOut      int64               `json:"bytes_out"`
	UniqueHosts   int64               `json:"unique_hosts"`
	UniquePaths   int64               `json:"unique_paths"`
	TopHosts      []profileRank       `json:"top_hosts"`
	TopPaths      []profileRank       `json:"top_paths"`
	Trend         []requestTrendPoint `json:"trend"`
	BucketSeconds int64               `json:"bucket_seconds"`
}

func profileRanks(rows []m.ProfileRank) (int64, []profileRank) {
	out := make([]profileRank, 0, len(rows))
	var n int64
	for _, r := range rows {
		n = r.DistinctValues
		out = append(out, profileRank{Value: r.Value, Requests: r.Hits})
	}
	return n, out
}

// IPProfileStatsHandler returns a bounded analysis of the selected address.
// @Summary IP 画像的访问趋势与热门主机和路径
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Param remote_addr query string true "清单中的单个 IP，精确匹配"
// @Param waf_action query string false "all、observed、blocked，省略时统计全部请求"
// @Param hours query int false "1 至 720 小时，默认 24"
// @Param until query string false "清单返回的截止时间"
// @Success 200 {object} response.Any{data=profileStats}
// @Failure 400 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/access-logs/ip-profiles/stats [get]
func IPProfileStatsHandler(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if _, ok := requestAdmin(c); !ok {
		return
	}
	q, err := readProfileQuery(c)
	if abortObservabilityError(c, err) {
		return
	}
	// Reuse the validated time/action window. Preserve the raw spelling used
	// for grouping instead of expanding equivalent network representations.
	if q.RemoteAddrRange == nil || strings.Contains(c.Query("remote_addr"), "/") {
		response.AbortWithError(c, http.StatusBadRequest, "one IP address required")
		return
	}
	q.RemoteAddr, q.RemoteAddrRange = c.Query("remote_addr"), nil
	const timeout = 8 * time.Second
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()
	report, err := cpobs.IPProfileStats(ctx, q)
	if err != nil {
		response.AbortWithError(c, http.StatusServiceUnavailable, "IP statistics unavailable")
		return
	}
	totals := report.Summary
	out := profileStats{
		RemoteAddr: q.RemoteAddr, Since: q.Since, Until: q.Until, Requests: totals.RequestCount, ServerErrors: totals.ErrorCount,
		BytesIn: totals.RequestLength, BytesOut: totals.BytesSent, Trend: requestTrend(q, report.Timeline), BucketSeconds: report.Timeline.StepSeconds,
	}
	out.UniqueHosts, out.TopHosts = profileRanks(report.Hosts)
	out.UniquePaths, out.TopPaths = profileRanks(report.Paths)
	c.JSON(http.StatusOK, response.OK(out))
}
