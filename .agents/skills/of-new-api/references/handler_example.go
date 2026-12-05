// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package references

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// customRequest 客户端请求体 DTO
type customRequest struct {
	Payload string `json:"payload" binding:"required,min=1,max=100"`
}

// customResponse API 响应体 DTO
type customResponse struct {
	Result string `json:"result"`
}

// HandleCustomBusiness 示例 API Handler
// @Summary 示例定制业务接口
// @Description 接收数据载荷，调用控制面用例或 logics 执行核心逻辑，并返回统一格式的 JSON 结果。
// @Tags custom
// @Accept json
// @Produce json
// @Param request body customRequest true "业务请求参数"
// @Success 200 {object} response.Any "操作成功"
// @Failure 400 {object} response.ErrorResponse "参数错误"
// @Failure 500 {object} response.ErrorResponse "服务异常"
// @Router /api/v1/custom/business [post]
func HandleCustomBusiness(c *gin.Context) {
	// 1. 参数绑定与校验
	var req customRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.AbortBadRequest(c, "invalidPayload")
		return
	}

	// 2. 从上下文提取当前用户（例如结合 oauth.LoginRequired() 使用）
	userID := int64(9527)

	// 3. 调用无 *gin.Context 依赖的控制面用例或 logics.go（传入 c.Request.Context()）
	resText, err := ProcessLocalBusiness(c.Request.Context(), userID, req.Payload)
	if err != nil {
		response.AbortInternal(c, "customActionFailed")
		return
	}

	// 4. 返回符合信封规范 { "error_msg": "", "data": ... } 的统一成功响应
	c.JSON(http.StatusOK, response.OK(customResponse{
		Result: resText,
	}))
}
