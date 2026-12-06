// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package task

import (
	"errors"
	"net/http"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin"
	infratask "github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

func abortTaskAPIError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		switch apiErr.status {
		case http.StatusBadRequest:
			response.AbortBadRequest(c, apiErr.message)
		case http.StatusNotFound:
			response.AbortNotFound(c, apiErr.message)
		default:
			response.AbortInternal(c, apiErr.message)
		}
		return
	}
	logger.ErrorF(c.Request.Context(), "[TaskAdmin] unexpected error: %v", err)
	response.AbortInternal(c, TaskInternalError)
}

// ListTaskTypes 获取支持的任务类型列表
// @Summary 获取支持的任务类型
// @Description 返回系统支持的所有可调度任务类型列表，包括任务名称、描述、是否支持时间范围等元数据，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]infratask.TaskMeta} "任务类型列表"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Router /api/v1/admin/tasks/types [get]
func ListTaskTypes(c *gin.Context) {
	c.JSON(http.StatusOK, response.OK(listLocalizedTaskTypes(response.Locale(c), infratask.GetDispatchableTasks())))
}

// DispatchTaskRequest 下发任务请求
type DispatchTaskRequest struct {
	TaskType  string     `json:"task_type" binding:"required"`
	StartTime *time.Time `json:"start_time"`
	EndTime   *time.Time `json:"end_time"`
	UserID    *uint64    `json:"user_id"`
	Payload   string     `json:"payload"`
}

// DispatchTask 下发任务
// @Summary 下发异步任务
// @Description 手动触发指定类型的异步任务，支持指定时间范围和用户，需要管理员权限
// @Tags admin
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param request body DispatchTaskRequest true "任务请求参数"
// @Success 200 {object} response.Any{data=string} "任务已入队"
// @Failure 400 {object} response.Any "任务类型不存在或参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "任务入队失败"
// @Router /api/v1/admin/tasks/dispatch [post]
func DispatchTask(c *gin.Context) {
	var req DispatchTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.WarnF(c.Request.Context(), "[TaskAdmin] invalid dispatch payload: %v", err)
		response.AbortBadRequest(c, InvalidTaskParams)
		return
	}

	taskID, err := dispatchAdminTask(c.Request.Context(), req)
	if err != nil {
		abortTaskAPIError(c, err)
		return
	}

	c.JSON(http.StatusOK, response.OK(taskID))
}

// ListTaskExecutions 查询任务执行记录列表
// @Summary 查询任务执行记录
// @Description 分页查询任务执行记录，支持按状态和任务类型筛选，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Param status query string false "状态筛选 (pending/running/succeeded/failed)"
// @Param task_type query string false "任务类型筛选"
// @Param task_type_prefix query string false "任务类型前缀筛选（与 task_type / task_types 互斥，精确类型优先）"
// @Param task_types query string false "逗号分隔的精确任务类型列表（IN 筛选，优先于前缀）"
// @Param page query int false "页码" default(1)
// @Param page_size query int false "每页条数" default(20)
// @Success 200 {object} response.Any{data=ListTaskExecutionsResponse} "任务执行记录列表"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Router /api/v1/admin/tasks/executions [get]
func ListTaskExecutions(c *gin.Context) {
	var req model.ListTaskExecutionsRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		logger.WarnF(c.Request.Context(), "[TaskAdmin] invalid execution query: %v", err)
		response.AbortBadRequest(c, InvalidTaskParams)
		return
	}

	res, err := listAdminTaskExecutions(c.Request.Context(), response.Locale(c), req)
	if err != nil {
		abortTaskAPIError(c, err)
		return
	}

	c.JSON(http.StatusOK, response.OK(res))
}

// GetTaskExecution 查询单条任务执行详情
// @Summary 查询任务执行详情
// @Description 根据 ID 查询任务执行记录详情，包含完整执行日志，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Param id path int true "任务执行记录 ID"
// @Success 200 {object} response.Any{data=model.TaskExecution} "任务执行详情"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 404 {object} response.Any "记录不存在"
// @Router /api/v1/admin/tasks/executions/{id} [get]
func GetTaskExecution(c *gin.Context) {
	id, ok := httpx.PositiveUint64Param(c, "id", admin.InvalidTaskExecutionID)
	if !ok {
		return
	}

	execution, err := getAdminTaskExecution(c.Request.Context(), response.Locale(c), id)
	if err != nil {
		abortTaskAPIError(c, err)
		return
	}

	c.JSON(http.StatusOK, response.OK(execution))
}

// RetryTask 重试失败的任务
// @Summary 重试失败任务
// @Description 重新下发一条失败的任务，创建新的执行记录，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Param id path int true "任务执行记录 ID"
// @Success 200 {object} response.Any{data=string} "新任务的 TaskID"
// @Failure 400 {object} response.Any "任务不支持重试或参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 404 {object} response.Any "记录不存在"
// @Failure 500 {object} response.Any "重试失败"
// @Router /api/v1/admin/tasks/executions/{id}/retry [post]
func RetryTask(c *gin.Context) {
	id, ok := httpx.PositiveUint64Param(c, "id", admin.InvalidTaskExecutionID)
	if !ok {
		return
	}

	newTaskID, err := retryAdminTask(c.Request.Context(), id)
	if err != nil {
		abortTaskAPIError(c, err)
		return
	}

	c.JSON(http.StatusOK, response.OK(newTaskID))
}

// ListSchedules 获取定时任务列表
// @Summary 获取定时任务列表
// @Description 返回管理员可管理的定时任务配置列表，包括名称、关联的异步任务类型、Cron 表达式和启用状态；系统内部排程不会暴露，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]model.Schedule} "定时任务列表"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Router /api/v1/admin/tasks/schedules [get]
func ListSchedules(c *gin.Context) {
	schedules, err := listAdminSchedules(c.Request.Context(), response.Locale(c))
	if err != nil {
		abortTaskAPIError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(schedules))
}

// CreateScheduleRequest 创建定时任务请求
type CreateScheduleRequest struct {
	Name           string `json:"name" binding:"required"`
	TaskType       string `json:"task_type" binding:"required"`
	Cron           string `json:"cron" binding:"required"`
	Payload        string `json:"payload"`
	IsActive       *bool  `json:"is_active" binding:"required"`
	HideSuccessLog bool   `json:"hide_success_log"`
}

// CreateSchedule 创建定时任务
// @Summary 创建定时任务
// @Description 新增一个动态定时任务配置，关联已有的异步任务，配置 Cron 表达式和执行参数，并触发调度器热加载，需要管理员权限
// @Tags admin
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param request body CreateScheduleRequest true "创建定时任务请求参数"
// @Success 200 {object} response.Any{data=model.Schedule} "创建成功的定时任务信息"
// @Failure 400 {object} response.Any "Cron 表达式无效、异步任务类型不存在或参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "保存定时任务失败"
// @Router /api/v1/admin/tasks/schedules [post]
func CreateSchedule(c *gin.Context) {
	var req CreateScheduleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.WarnF(c.Request.Context(), "[TaskAdmin] invalid create schedule payload: %v", err)
		response.AbortBadRequest(c, InvalidTaskParams)
		return
	}

	schedule, err := createAdminSchedule(c.Request.Context(), req)
	if err != nil {
		abortTaskAPIError(c, err)
		return
	}

	c.JSON(http.StatusOK, response.OK(schedule))
}

// UpdateScheduleRequest 修改定时任务请求
type UpdateScheduleRequest struct {
	Name           string `json:"name" binding:"required"`
	TaskType       string `json:"task_type" binding:"required"`
	Cron           string `json:"cron" binding:"required"`
	Payload        string `json:"payload"`
	IsActive       *bool  `json:"is_active" binding:"required"`
	HideSuccessLog *bool  `json:"hide_success_log"`
}

// UpdateSchedule 修改定时任务
// @Summary 修改定时任务
// @Description 修改定时任务配置并触发调度器热加载，需要管理员权限。省略 hide_success_log 时保留原值。
// @Tags admin
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "定时任务 ID"
// @Param request body UpdateScheduleRequest true "修改定时任务请求参数"
// @Success 200 {object} response.Any{data=model.Schedule} "修改后的定时任务信息"
// @Failure 400 {object} response.Any "Cron 表达式无效、参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 404 {object} response.Any "定时任务不存在"
// @Failure 500 {object} response.Any "修改定时任务失败"
// @Router /api/v1/admin/tasks/schedules/{id} [put]
func UpdateSchedule(c *gin.Context) {
	id, ok := httpx.PositiveUint64Param(c, "id", InvalidScheduleID)
	if !ok {
		return
	}
	var req UpdateScheduleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.WarnF(c.Request.Context(), "[TaskAdmin] invalid update schedule payload: %v", err)
		response.AbortBadRequest(c, InvalidTaskParams)
		return
	}

	schedule, err := updateAdminSchedule(c.Request.Context(), id, req)
	if err != nil {
		abortTaskAPIError(c, err)
		return
	}

	c.JSON(http.StatusOK, response.OK(schedule))
}

// DeleteSchedule 删除定时任务
// @Summary 删除定时任务
// @Description 删除指定的定时任务配置，并触发调度器热加载，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Param id path int true "定时任务 ID"
// @Success 200 {object} response.Any{data=string} "删除结果"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 404 {object} response.Any "定时任务不存在"
// @Failure 500 {object} response.Any "删除定时任务失败"
// @Router /api/v1/admin/tasks/schedules/{id} [delete]
func DeleteSchedule(c *gin.Context) {
	id, ok := httpx.PositiveUint64Param(c, "id", InvalidScheduleID)
	if !ok {
		return
	}

	if err := deleteAdminSchedule(c.Request.Context(), id); err != nil {
		abortTaskAPIError(c, err)
		return
	}

	c.JSON(http.StatusOK, response.OKNil())
}
