// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package task

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/infra/task/scheduler"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/robfig/cron/v3"
)

type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return e.message }

func badRequestError(msg string) error {
	return &apiError{status: http.StatusBadRequest, message: msg}
}

func notFoundError(msg string) error {
	return &apiError{status: http.StatusNotFound, message: msg}
}

func internalError(msg string) error {
	return &apiError{status: http.StatusInternalServerError, message: msg}
}

// ListTaskExecutionsResponse 分页任务执行记录响应。
type ListTaskExecutionsResponse struct {
	Items    []model.TaskExecution `json:"items"`
	Total    int64                 `json:"total"`
	Page     int                   `json:"page"`
	PageSize int                   `json:"page_size"`
}

func listLocalizedTaskTypes(locale string, metas []task.TaskMeta) []task.TaskMeta {
	for index := range metas {
		metas[index] = localizeTaskMeta(locale, metas[index])
	}
	return metas
}

func dispatchAdminTask(ctx context.Context, req DispatchTaskRequest) (string, error) {
	meta := getAdminTaskMeta(req.TaskType)
	if meta == nil {
		return "", badRequestError(InvalidTaskType)
	}

	validated, err := validateTaskPayload(meta.AsynqTask, req.Payload)
	if err != nil {
		return "", badRequestError(err.Error())
	}

	taskID, err := task.DispatchTask(ctx, req.TaskType, validated, "manual")
	if err != nil {
		logger.ErrorF(ctx, "[TaskAdmin] Failed to dispatch task type=%s: %v", req.TaskType, err)
		return "", internalError(TaskDispatchFailed)
	}
	return taskID, nil
}

func listAdminTaskExecutions(ctx context.Context, locale string, req model.ListTaskExecutionsRequest) (*ListTaskExecutionsResponse, error) {
	if req.TaskType != "" {
		if meta := task.GetTaskMeta(req.TaskType); meta != nil {
			req.TaskType = meta.AsynqTask
		}
	}

	executions, total, err := repository.ListTaskExecutions(ctx, req)
	if err != nil {
		logger.ErrorF(ctx, "[TaskAdmin] Failed to list task executions: %v", err)
		return nil, internalError(TaskQueryFailed)
	}

	return &ListTaskExecutionsResponse{
		Items:    localizeTaskExecutions(locale, executions),
		Total:    total,
		Page:     req.Page,
		PageSize: req.PageSize,
	}, nil
}

func getAdminTaskExecution(ctx context.Context, locale string, id uint64) (*model.TaskExecution, error) {
	execution, err := repository.GetTaskExecutionByID(ctx, id)
	if err != nil {
		return nil, notFoundError(TaskNotFound)
	}
	localized := localizeTaskExecution(locale, *execution)
	return &localized, nil
}

func retryAdminTask(ctx context.Context, id uint64) (string, error) {
	newTaskID, err := task.RetryTask(ctx, id)
	if err != nil {
		var retryErr *task.RetryError
		switch {
		case errors.As(err, &retryErr) && retryErr.NotFound:
			return "", notFoundError(retryErr.Error())
		case retryErr != nil:
			return "", badRequestError(retryErr.Error())
		default:
			logger.ErrorF(ctx, "[TaskAdmin] Failed to retry task execution id=%d: %v", id, err)
			return "", internalError(TaskRetryFailed)
		}
	}
	return newTaskID, nil
}

func listAdminSchedules(ctx context.Context, locale string) ([]model.Schedule, error) {
	schedules, err := repository.ListSchedules(ctx)
	if err != nil {
		logger.ErrorF(ctx, "[TaskAdmin] Failed to list schedules: %v", err)
		return nil, internalError(ScheduleQueryFailed)
	}
	visible := make([]model.Schedule, 0, len(schedules))
	for _, schedule := range schedules {
		meta := task.GetTaskMeta(schedule.TaskType)
		if meta != nil && meta.InternalOnly {
			continue
		}
		schedule.Name = localizeScheduleName(locale, schedule.Name, meta)
		visible = append(visible, schedule)
	}
	return visible, nil
}

func createAdminSchedule(ctx context.Context, req CreateScheduleRequest) (*model.Schedule, error) {
	validated, err := validateScheduleInput(req.TaskType, req.Cron, req.Payload)
	if err != nil {
		return nil, err
	}

	schedule := &model.Schedule{
		Name:           req.Name,
		TaskType:       req.TaskType,
		Cron:           req.Cron,
		Payload:        string(validated),
		IsActive:       *req.IsActive,
		HideSuccessLog: req.HideSuccessLog,
	}

	if err := repository.CreateSchedule(ctx, schedule); err != nil {
		logger.ErrorF(ctx, "[TaskAdmin] Failed to create schedule name=%s: %v", req.Name, err)
		return nil, internalError(ScheduleSaveFailed)
	}

	reloadSchedulerBestEffort(ctx)
	return schedule, nil
}

func updateAdminSchedule(ctx context.Context, id uint64, req UpdateScheduleRequest) (*model.Schedule, error) {
	schedule, err := repository.GetScheduleByID(ctx, id)
	if err != nil {
		return nil, notFoundError(ScheduleNotFound)
	}
	if isInternalOnlyTask(schedule.TaskType) {
		return nil, badRequestError(InvalidTaskType)
	}

	validated, err := validateScheduleInput(req.TaskType, req.Cron, req.Payload)
	if err != nil {
		return nil, err
	}

	schedule.Name = req.Name
	schedule.TaskType = req.TaskType
	schedule.Cron = req.Cron
	schedule.Payload = string(validated)
	schedule.IsActive = *req.IsActive
	if req.HideSuccessLog != nil {
		schedule.HideSuccessLog = *req.HideSuccessLog
	}

	if err := repository.UpdateSchedule(ctx, schedule); err != nil {
		logger.ErrorF(ctx, "[TaskAdmin] Failed to update schedule id=%d: %v", id, err)
		return nil, internalError(ScheduleSaveFailed)
	}

	reloadSchedulerBestEffort(ctx)
	return schedule, nil
}

func deleteAdminSchedule(ctx context.Context, id uint64) error {
	schedule, err := repository.GetScheduleByID(ctx, id)
	if err != nil {
		return notFoundError(ScheduleNotFound)
	}
	if isInternalOnlyTask(schedule.TaskType) {
		return badRequestError(InvalidTaskType)
	}

	if err := repository.DeleteSchedule(ctx, id); err != nil {
		logger.ErrorF(ctx, "[TaskAdmin] Failed to delete schedule id=%d: %v", id, err)
		return internalError(ScheduleDeleteFailed)
	}

	reloadSchedulerBestEffort(ctx)
	return nil
}

func validateScheduleInput(taskType, cronExpr, payload string) ([]byte, error) {
	if _, err := cron.ParseStandard(cronExpr); err != nil {
		return nil, badRequestError(InvalidCronExpression)
	}
	meta := getAdminTaskMeta(taskType)
	if meta == nil {
		return nil, badRequestError(InvalidTaskType)
	}
	validated, err := validateTaskPayload(meta.AsynqTask, payload)
	if err != nil {
		return nil, badRequestError(err.Error())
	}
	return validated, nil
}

func validateTaskPayload(asynqTaskType, rawPayload string) ([]byte, error) {
	var payloadBytes []byte
	if strings.TrimSpace(rawPayload) != "" {
		payloadBytes = []byte(rawPayload)
	}
	return task.ValidateAndNormalizePayload(asynqTaskType, payloadBytes)
}

func reloadSchedulerBestEffort(ctx context.Context) {
	if err := scheduler.ReloadScheduler(context.WithoutCancel(ctx)); err != nil {
		logger.ErrorF(ctx, "[TaskAdmin] Failed to reload scheduler: %v", err)
	}
}

func isInternalOnlyTask(taskType string) bool {
	meta := task.GetTaskMeta(taskType)
	return meta != nil && meta.InternalOnly
}

func getAdminTaskMeta(taskType string) *task.TaskMeta {
	meta := task.GetTaskMeta(taskType)
	if meta == nil || meta.InternalOnly {
		return nil
	}
	return meta
}
