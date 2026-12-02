// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// ListPoolsHandler lists all tunnel relay pools.
// @Summary 获取中继节点池列表
// @Description 返回全部中继节点池及其中继、隧道数量统计
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]tunnel.PoolView} "中继节点池列表"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-pools [get]
func ListPoolsHandler(c *gin.Context) {
	pools, err := ListPools(c.Request.Context())
	if handleTunnelLogicError(c, err, errPoolNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(pools))
}

// GetPoolHandler gets one tunnel relay pool by ID.
// @Summary 获取中继节点池详情
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继池 ID"
// @Success 200 {object} response.Any{data=tunnel.PoolView} "中继池详情"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "中继池不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-pools/{id} [get]
func GetPoolHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	pool, err := GetPool(c.Request.Context(), id)
	if handleTunnelLogicError(c, err, errPoolNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(pool))
}

// CreatePoolHandler creates a new tunnel relay pool.
// @Summary 创建中继节点池
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param body body tunnel.PoolInput true "中继池参数"
// @Success 200 {object} response.Any{data=tunnel.PoolView} "创建成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 409 {object} response.Any "pool_key 已存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-pools [post]
func CreatePoolHandler(c *gin.Context) {
	var input PoolInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	view, err := CreatePool(c.Request.Context(), input)
	if handleTunnelLogicError(c, err, errPoolNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// UpdatePoolHandler updates an existing tunnel relay pool.
// @Summary 更新中继节点池
// @Tags openflare-tunnel
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继池 ID"
// @Param body body tunnel.PoolInput true "中继池参数"
// @Success 200 {object} response.Any{data=tunnel.PoolView} "更新成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "中继池不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-pools/{id}/update [post]
func UpdatePoolHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input PoolInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	view, err := UpdatePool(c.Request.Context(), id, input)
	if handleTunnelLogicError(c, err, errPoolNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// DeletePoolHandler deletes an empty non-default relay pool.
// @Summary 删除中继节点池
// @Tags openflare-tunnel
// @Produce json
// @Security SessionCookie
// @Param id path int true "中继池 ID"
// @Success 200 {object} response.Any{data=string} "删除成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 404 {object} response.Any "中继池不存在"
// @Failure 409 {object} response.Any "默认池或非空池不可删除"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/tunnel-pools/{id}/delete [post]
func DeletePoolHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	if err := DeletePool(c.Request.Context(), id); handleTunnelLogicError(c, err, errPoolNotFound) {
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}
