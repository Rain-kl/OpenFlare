// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package task 提供任务管理接口
package task

// 任务管理相关错误消息
const (
	InvalidTaskParams     = "Invalid task parameters"
	InvalidTaskType       = "Invalid task type"
	TaskDispatchFailed    = "Failed to dispatch task"
	TaskNotFound          = "Task execution was not found"
	TaskRetryFailed       = "Failed to retry task"
	TaskInternalError     = "Task operation failed"
	InvalidCronExpression = "Invalid Cron expression"
	ScheduleNotFound      = "Schedule was not found"
	ScheduleSaveFailed    = "Failed to save schedule"
	ScheduleDeleteFailed  = "Failed to delete schedule"
	TaskQueryFailed       = "Failed to query task executions"
	ScheduleQueryFailed   = "Failed to query schedules"
	InvalidScheduleID     = "Invalid schedule ID"
)
