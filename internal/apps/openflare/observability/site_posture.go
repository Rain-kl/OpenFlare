// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

type sitePostureView struct {
	SiteRouteID uint64     `json:"site_route_id,string"`
	Name        string     `json:"name"`
	Ongoing     int64      `json:"ongoing"`
	Blocked     int64      `json:"blocked"`
	Requests    int64      `json:"requests"`
	Last        *time.Time `json:"last,omitempty"`
}

type sitePosturePage struct {
	Items         []sitePostureView `json:"items"`
	Sites         int               `json:"sites"`
	ActiveSites   int               `json:"active_sites"`
	QuietSites    int               `json:"quiet_sites"`
	Ongoing       int64             `json:"ongoing"`
	Blocked       int64             `json:"blocked"`
	OutsideRoster int64             `json:"outside_roster"`
	AsOf          time.Time         `json:"as_of"`
	GapSeconds    int64             `json:"gap_seconds"`
	Page          int               `json:"page"`
	PageSize      int               `json:"page_size"`
	HasMore       bool              `json:"has_more"`
}

func buildSitePosture(sites []cpsite.EnabledSite, hits []model.SiteObservations, now time.Time, page, size int) sitePosturePage {
	out := sitePosturePage{AsOf: now, Page: page, PageSize: size, Sites: len(sites), GapSeconds: int64(model.IncidentGap / time.Second)}
	byID := make(map[uint64]model.SiteObservations, len(hits))
	for _, item := range hits {
		byID[item.SiteRouteID] = item
	}
	rows := make([]sitePostureView, 0, len(sites))
	for _, site := range sites {
		activity, found := byID[site.ID]
		row := sitePostureView{SiteRouteID: site.ID, Name: site.SiteName, Ongoing: activity.Ongoing, Blocked: activity.Blocked, Requests: activity.Requests}
		if found {
			delete(byID, site.ID)
			last := time.UnixMicro(activity.LastUs).UTC()
			row.Last = &last
			out.Ongoing += row.Ongoing
			out.Blocked += row.Blocked
			if row.Ongoing > 0 {
				out.ActiveSites++
			}
		}
		rows = append(rows, row)
	}
	// Unknown ownership, removed and disabled routes are not healthy sites.
	for _, item := range byID {
		out.OutsideRoster += item.Requests
	}
	out.QuietSites = out.Sites - out.ActiveSites
	slices.SortFunc(rows, func(a, b sitePostureView) int {
		if n := cmp.Compare(b.Ongoing, a.Ongoing); n != 0 {
			return n
		}
		if n := cmp.Compare(b.Blocked, a.Blocked); n != 0 {
			return n
		}
		if n := cmp.Compare(b.Requests, a.Requests); n != 0 {
			return n
		}
		return cmp.Compare(a.SiteRouteID, b.SiteRouteID)
	})
	from := min(page*size, len(rows))
	to := min(from+size, len(rows))
	out.HasMore = to < len(rows)
	out.Items = rows[from:to]
	return out
}

// SitePostureHandler lists the enabled sites and their verified security hits.
// @Summary 查询启用站点近一小时的安全命中和当前事件
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Param p query int false "页码，从 0 开始"
// @Param page_size query int false "每页条数，最多 200"
// @Success 200 {object} response.Any{data=sitePosturePage}
// @Failure 400 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/access-logs/site-posture [get]
func SitePostureHandler(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if _, ok := requestAdmin(c); !ok {
		return
	}
	if !validRequestPagination(c) {
		response.AbortBadRequest(c, "Invalid site posture page")
		return
	}
	page, _ := strconv.Atoi(c.Query("p"))
	size, _ := strconv.Atoi(c.Query("page_size"))
	size = normalizeAccessLogPageSize(size)
	const budget = 8 * time.Second
	const maxSites = 10000
	ctx, cancel := context.WithTimeout(c.Request.Context(), budget)
	defer cancel()
	now := time.Now().UTC().Truncate(time.Microsecond)
	sites, err := cpsite.ListEnabledSites(ctx, maxSites+1)
	if err != nil || len(sites) > maxSites {
		response.AbortWithError(c, http.StatusServiceUnavailable, "Site inventory unavailable")
		return
	}
	activity, err := cpobs.SiteObservations(ctx, now, maxSites+1)
	if err != nil || len(activity) > maxSites {
		response.AbortWithError(c, http.StatusServiceUnavailable, "Site posture unavailable")
		return
	}
	c.JSON(http.StatusOK, response.OK(buildSitePosture(sites, activity, now, page, size)))
}
