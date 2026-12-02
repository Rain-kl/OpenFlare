// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package zone

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// ListHandler lists registered Zones.
// @Summary 获取 Zone 列表
// @Tags openflare-zone
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]zone.ListItem}
// @Failure 500 {object} response.Any
// @Router /api/v1/d/zones [get]
func ListHandler(c *gin.Context) {
	items, err := List(c.Request.Context())
	if abort(c, err, errZoneNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(items))
}

// CreateHandler creates a registered root domain.
// @Summary 创建 Zone
// @Tags openflare-zone
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param body body zone.Input true "Zone 参数"
// @Success 200 {object} response.Any{data=model.Zone}
// @Failure 400 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/zones [post]
func CreateHandler(c *gin.Context) {
	var input Input
	if !httpx.BindJSON(c, &input) {
		return
	}
	item, err := Create(c.Request.Context(), input)
	if abort(c, err, errZoneNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(item))
}

// GetOverviewHandler returns a Zone and its explicit domains.
// @Summary 获取 Zone 概览
// @Tags openflare-zone
// @Produce json
// @Security SessionCookie
// @Param id path int true "Zone ID"
// @Success 200 {object} response.Any{data=zone.Overview}
// @Failure 400 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/zones/{id}/overview [get]
func GetOverviewHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	item, err := GetOverview(c.Request.Context(), id)
	if abort(c, err, errZoneNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(item))
}

// GetStatsHandler returns Zone traffic metrics for a time range.
// @Summary 获取 Zone 流量统计
// @Description 按 Zone 下全部域名聚合访问日志：唯一访问者、请求总数、已提供数据（字节）。range 支持 24h/7d/30d。
// @Tags openflare-zone
// @Produce json
// @Security SessionCookie
// @Param id path int true "Zone ID"
// @Param range query string false "时间范围：24h（默认）、7d、30d"
// @Success 200 {object} response.Any{data=zone.Stats}
// @Failure 400 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/zones/{id}/stats [get]
func GetStatsHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	item, err := GetStats(c.Request.Context(), id, c.Query("range"))
	if abort(c, err, errZoneNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(item))
}

// UpdateHandler updates a Zone.
// @Summary 更新 Zone
// @Tags openflare-zone
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "Zone ID"
// @Param body body zone.Input true "Zone 参数"
// @Success 200 {object} response.Any{data=model.Zone}
// @Failure 400 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/zones/{id}/update [post]
func UpdateHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input Input
	if !httpx.BindJSON(c, &input) {
		return
	}
	item, err := Update(c.Request.Context(), id, input)
	if abort(c, err, errZoneNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(item))
}

// DeleteHandler deletes a Zone with no remaining domains.
// @Summary 删除 Zone
// @Tags openflare-zone
// @Produce json
// @Security SessionCookie
// @Param id path int true "Zone ID"
// @Success 200 {object} response.Any
// @Failure 400 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/zones/{id}/delete [post]
func DeleteHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	if err := Delete(c.Request.Context(), id); abort(c, err, errZoneNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// CreateDomainHandler creates an exact or wildcard FQDN under a Zone.
// @Summary 创建 Zone 域名
// @Description 支持具体域名或最左侧完整标签为 * 的通配符域名，例如 *.s3.example.com；域名必须属于当前 Zone。
// @Tags openflare-zone
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "Zone ID"
// @Param body body zone.DomainInput true "域名参数"
// @Success 200 {object} response.Any{data=model.ZoneDomain}
// @Failure 400 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/zones/{id}/domains [post]
func CreateDomainHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input DomainInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	item, err := CreateDomain(c.Request.Context(), id, input)
	if abort(c, err, errZoneNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(item))
}

// UpdateDomainHandler updates a Zone domain.
// @Summary 更新 Zone 域名
// @Description 支持具体域名与通配符域名互相修改；通配符仅允许出现在最左侧完整标签，且域名必须属于当前 Zone。
// @Tags openflare-zone
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "Zone ID"
// @Param domainId path int true "域名 ID"
// @Param body body zone.DomainInput true "域名参数"
// @Success 200 {object} response.Any{data=model.ZoneDomain}
// @Failure 400 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/zones/{id}/domains/{domainId}/update [post]
func UpdateDomainHandler(c *gin.Context) {
	zoneID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	domainID, ok := httpx.NamedIDParam(c, "domainId")
	if !ok {
		return
	}
	var input DomainInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	item, err := UpdateDomain(c.Request.Context(), zoneID, domainID, input)
	if abort(c, err, errDomainNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(item))
}

// DeleteDomainHandler deletes a Zone domain not bound to a proxy route.
// @Summary 删除 Zone 域名
// @Tags openflare-zone
// @Produce json
// @Security SessionCookie
// @Param id path int true "Zone ID"
// @Param domainId path int true "域名 ID"
// @Success 200 {object} response.Any
// @Failure 400 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/zones/{id}/domains/{domainId}/delete [post]
func DeleteDomainHandler(c *gin.Context) {
	zoneID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	domainID, ok := httpx.NamedIDParam(c, "domainId")
	if !ok {
		return
	}
	if err := DeleteDomain(c.Request.Context(), zoneID, domainID); abort(c, err, errDomainNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// CleanupUnlinkedDomainsHandler removes all Zone domains not bound to a proxy route.
// @Summary 一键清理未关联路由的 Zone 域名
// @Description 删除指定 Zone 下所有未关联代理路由的域名及关联的 Cloudflare 指向成员，需要管理员权限
// @Tags openflare-zone
// @Produce json
// @Security SessionCookie
// @Param id path int true "Zone ID"
// @Success 200 {object} response.Any{data=zone.CleanupUnlinkedDomainsResult} "清理结果"
// @Failure 400 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/zones/{id}/domains/cleanup-unlinked [post]
func CleanupUnlinkedDomainsHandler(c *gin.Context) {
	zoneID, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	result, err := CleanupUnlinkedDomains(c.Request.Context(), zoneID)
	if abort(c, err, errZoneNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(result))
}
