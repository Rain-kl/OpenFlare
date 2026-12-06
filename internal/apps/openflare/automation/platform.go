// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	adminstatus "github.com/Rain-kl/OpenFlare/internal/apps/admin/status"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/automation/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/option"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/uptimekuma"
	infradiskcache "github.com/Rain-kl/OpenFlare/internal/infra/diskcache"
	infratask "github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/infra/task/scheduler"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/robfig/cron/v3"
)

const (
	defaultAdminLogsLimit     = 200
	maxAdminLogsLimit         = 500
	defaultTaskExecPageSize   = 20
	maxTaskExecPageSize       = 100
	defaultAuditPageSize      = 20
	maxAuditPageSize          = 100
)

// AdminSystemStatus aliases adminstatus.SystemStatusResponse for Swagger documentation resolution.
type AdminSystemStatus = adminstatus.SystemStatusResponse

// AdminLogDBStatus aliases adminstatus.LogDatabaseStatus for Swagger documentation resolution.
type AdminLogDBStatus = adminstatus.LogDatabaseStatus

// AdminDiskCacheStatus aliases infradiskcache.Status for Swagger documentation resolution.
type AdminDiskCacheStatus = infradiskcache.Status

// GeoIPLookupResult aliases option.GeoIPLookupView for Swagger documentation resolution.
type GeoIPLookupResult = option.GeoIPLookupView

// AdminAuditPage aliases store.AuditPage for Swagger documentation resolution.
type AdminAuditPage = store.AuditPage

// AdminTaskMeta aliases infratask.TaskMeta for Swagger documentation resolution.
type AdminTaskMeta = infratask.TaskMeta

// AdminTaskExecution aliases model.TaskExecution for Swagger documentation resolution.
type AdminTaskExecution = model.TaskExecution

// AdminSchedule aliases model.Schedule for Swagger documentation resolution.
type AdminSchedule = model.Schedule

// SafeOptionItem represents a non-secret key/value business configuration entry.
type SafeOptionItem struct {
	// Configuration key name.
	Key string `json:"key" binding:"required" minLength:"1" maxLength:"128"`
	// String-encoded configuration value.
	Value string `json:"value"`
}

// SafeOptionList wraps non-secret business options.
type SafeOptionList struct {
	Results []SafeOptionItem `json:"results"`
}

// SafeOptionUpdateBody updates one or more allowlisted non-secret business options.
type SafeOptionUpdateBody struct {
	// Allowlisted non-secret key/value pairs to validate and save.
	Options []SafeOptionItem `json:"options" binding:"required" minItems:"1"`
}

// PlatformActionState confirms completion of an administrative or sync operation.
type PlatformActionState struct {
	TargetID string `json:"target_id,omitempty"`
	State    string `json:"state"`
}

// AdminLogLine aliases logger.LogEntry for Swagger documentation resolution.
type AdminLogLine = logger.LogEntry

// AdminLogsPage wraps historical in-memory ring-buffer application log lines.
type AdminLogsPage struct {
	Lines      []AdminLogLine `json:"lines"`
	HasMore    bool           `json:"has_more"`
	NextCursor int            `json:"next_cursor"`
}

// AdminTaskTypeList wraps non-internal asynchronous task definitions.
type AdminTaskTypeList struct {
	Results []AdminTaskMeta `json:"results"`
}

// AdminTaskExecutionsPage wraps paginated task execution history records.
type AdminTaskExecutionsPage struct {
	Items    []AdminTaskExecution `json:"items"`
	Total    int64                `json:"total"`
	Page     int                  `json:"page"`
	PageSize int                  `json:"page_size"`
}

// AdminScheduleList wraps non-internal scheduled task definitions.
type AdminScheduleList struct {
	Results []AdminSchedule `json:"results"`
}

// AdminTaskDispatchReceipt confirms queued execution of a dispatched or retried task.
type AdminTaskDispatchReceipt struct {
	TaskID string `json:"task_id"`
	State  string `json:"state"`
}

// AdminTaskDispatchBody enqueues an asynchronous task allowed for manual dispatch.
type AdminTaskDispatchBody struct {
	// Dispatchable task type identifier from admin task-types.
	TaskType string `json:"task_type" binding:"required" minLength:"1" maxLength:"64"`
	// Optional JSON payload string validated against the task schema.
	Payload string `json:"payload,omitempty"`
}

// AdminScheduleBody creates or updates a dynamic non-internal task schedule.
type AdminScheduleBody struct {
	// Display name for the scheduled task.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Dispatchable non-internal task type identifier.
	TaskType string `json:"task_type" binding:"required" minLength:"1" maxLength:"64"`
	// Standard 5-field cron expression (for example "0 */6 * * *").
	Cron string `json:"cron" binding:"required" minLength:"1" maxLength:"64"`
	// Optional JSON payload string validated against the task schema.
	Payload string `json:"payload,omitempty"`
	// Whether the cron schedule is enabled.
	IsActive *bool `json:"is_active" binding:"required"`
	// Suppress execution log entries for successful runs.
	HideSuccessLog *bool `json:"hide_success_log,omitempty"`
}

func registerPlatformBindings(handlers map[string]operationFunc) {
	handlers["openflare_options_list"] = listSafeOptions
	handlers["openflare_options_update"] = updateSafeOptions
	handlers["openflare_geoip_lookup"] = lookupGeoIP
	handlers["openflare_uptimekuma_sync"] = syncUptimeKuma
	handlers["openflare_admin_status"] = getAdminSystemStatus
	handlers["openflare_admin_log_db"] = getAdminLogDatabaseStatus
	handlers["openflare_admin_cache_status"] = getAdminCacheStatus
	handlers["openflare_admin_cache_clear"] = clearAdminCache
	handlers["openflare_admin_logs"] = listAdminAppLogs
	handlers["openflare_admin_audit"] = listAdminAuditLogs
	handlers["openflare_admin_task_types"] = listAdminTaskTypes
	handlers["openflare_admin_task_dispatch"] = dispatchAdminTask
	handlers["openflare_admin_task_executions"] = listAdminTaskExecutions
	handlers["openflare_admin_task_execution_get"] = getAdminTaskExecution
	handlers["openflare_admin_task_retry"] = retryAdminTaskExecution
	handlers["openflare_admin_schedules"] = listAdminSchedules
	handlers["openflare_admin_schedule_create"] = createAdminSchedule
	handlers["openflare_admin_schedule_update"] = updateAdminSchedule
	handlers["openflare_admin_schedule_delete"] = deleteAdminSchedule
}

func parsePositiveUint64Param(input map[string]string, key string) (uint64, error) {
	raw := strings.TrimSpace(input[key])
	val, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || val == 0 {
		return 0, errors.New(key + " must be a positive decimal integer")
	}
	return val, nil
}

func findAdminTaskMeta(taskType string) (*infratask.TaskMeta, bool) {
	trimmed := strings.TrimSpace(taskType)
	if trimmed == "" {
		return nil, false
	}
	meta := infratask.GetTaskMeta(trimmed)
	if meta == nil {
		meta = infratask.GetTaskMetaByAsynqTask(trimmed)
	}
	if meta == nil || meta.InternalOnly {
		return nil, false
	}
	return meta, true
}

func isInternalTaskType(taskType string) bool {
	trimmed := strings.TrimSpace(taskType)
	if meta := infratask.GetTaskMeta(trimmed); meta != nil && meta.InternalOnly {
		return true
	}
	if meta := infratask.GetTaskMetaByAsynqTask(trimmed); meta != nil && meta.InternalOnly {
		return true
	}
	return false
}

// @ID openflare_options_list
// @Summary List non-secret OpenFlare options and templates
// @Description Return allowlisted non-secret OpenFlare business options including edge defaults, response templates, and feature toggles (secrets excluded).
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=SafeOptionList}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"option list","scope":"admin:read","effect":"read"}
// @Router /api/v1/automation/options [get]
func listSafeOptions(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	items, err := option.ListSafeBusinessOptions(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "list safe options", err)
	}
	results := make([]SafeOptionItem, 0, len(items))
	for _, item := range items {
		results = append(results, SafeOptionItem{Key: item.Key, Value: item.Value})
	}
	return SafeOptionList{Results: results}, nil
}

// @ID openflare_options_update
// @Summary Update allowlisted non-secret OpenFlare options
// @Description Validate and save non-secret business configuration or custom response HTML templates; tokens, passwords, and system keys are rejected.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body SafeOptionUpdateBody true "Allowlisted options to update"
// @Success 200 {object} OperationResponse{data=PlatformActionState}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"option update","scope":"admin:write","effect":"write"}
// @Router /api/v1/automation/options [patch]
func updateSafeOptions(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body SafeOptionUpdateBody
	if err := decodeBodyFields("openflare_options_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	mapped := make([]option.OpenFlareOption, 0, len(body.Options))
	for _, item := range body.Options {
		mapped = append(mapped, option.OpenFlareOption{Key: strings.TrimSpace(item.Key), Value: item.Value})
	}
	if err := option.UpdateSafeBusinessOptions(ctx, mapped); err != nil {
		return nil, resourceFailure(ctx, "update safe options", err)
	}
	return PlatformActionState{State: stateUpdated}, nil
}

// @ID openflare_geoip_lookup
// @Summary Lookup GeoIP location for an IP address
// @Description Resolve country, province, city, ASN, and coordinates using the configured GeoIP database or explicit provider.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param ip query string true "IPv4 or IPv6 address to resolve" minlength(1) maxlength(64)
// @Param provider query string false "Optional GeoIP provider override (for example geolite2, ip2region, netintel)" maxlength(32)
// @Success 200 {object} OperationResponse{data=GeoIPLookupResult}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"geoip lookup","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/geoip/lookup [get]
func lookupGeoIP(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	res, err := option.LookupGeoIP(ctx, strings.TrimSpace(input["provider"]), strings.TrimSpace(input["ip"]))
	if err != nil {
		return nil, resourceFailure(ctx, "lookup geoip", err)
	}
	return res, nil
}

// @ID openflare_uptimekuma_sync
// @Summary Trigger immediate Uptime Kuma monitor sync
// @Description Synchronize enabled OpenFlare proxy routes to the configured Uptime Kuma server.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=PlatformActionState}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"uptimekuma sync","scope":"admin:write","effect":"write"}
// @Router /api/v1/automation/uptimekuma/sync [post]
func syncUptimeKuma(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	if err := uptimekuma.SyncToUptimeKuma(ctx); err != nil {
		return nil, &operationError{http.StatusBadRequest, "UPTIME_KUMA_SYNC_FAILED", err.Error()}
	}
	return PlatformActionState{State: "synced"}, nil
}

// @ID openflare_admin_status
// @Summary Get control-plane runtime status
// @Description Return Go runtime uptime, goroutines, heap memory allocations, and garbage collection counters.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=AdminSystemStatus}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin status","scope":"admin:read","effect":"read"}
// @Router /api/v1/automation/admin/status [get]
func getAdminSystemStatus(_ context.Context, _ identity, _ map[string]string) (any, *operationError) {
	return adminstatus.CollectSystemStatus(), nil
}

// @ID openflare_admin_log_db
// @Summary Get log database status
// @Description Return active log database backend, retention settings, migration state, and ClickHouse writer queue health.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=AdminLogDBStatus}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin log-db","scope":"admin:read","effect":"read"}
// @Router /api/v1/automation/admin/status/log-database [get]
func getAdminLogDatabaseStatus(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	status, err := adminstatus.ReadLogDatabaseStatus(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "read log database status", err)
	}
	return status, nil
}

// @ID openflare_admin_cache_status
// @Summary Get disk cache runtime status
// @Description Return disk cache byte size, entry counts, TTL, and eviction policy configuration.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=AdminDiskCacheStatus}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin cache-status","scope":"admin:read","effect":"read"}
// @Router /api/v1/automation/admin/cache [get]
func getAdminCacheStatus(_ context.Context, _ identity, _ map[string]string) (any, *operationError) {
	cache := infradiskcache.GetGlobalCache()
	if cache == nil {
		return AdminDiskCacheStatus{}, nil
	}
	return cache.Status(), nil
}

// @ID openflare_admin_cache_clear
// @Summary Clear local disk cache
// @Description Purge cached entries stored in the controller local disk cache directory.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=PlatformActionState}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin cache-clear","scope":"admin:write","effect":"write"}
// @Router /api/v1/automation/admin/cache/clear [post]
func clearAdminCache(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	cache := infradiskcache.GetGlobalCache()
	if cache != nil {
		if err := cache.Clear(); err != nil {
			return nil, operationFailed(ctx, "openflare_admin_cache_clear", err)
		}
	}
	return PlatformActionState{State: "cleared"}, nil
}

// @ID openflare_admin_logs
// @Summary Read controller in-memory application logs
// @Description Return recent lines from the controller ring buffer starting from optional cursor (0 for latest).
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param cursor query integer false "Ring-buffer index cursor (0 returns newest entries)" minimum(0) default(0)
// @Param limit query integer false "Maximum lines to return (1-500)" minimum(1) maximum(500) default(200)
// @Success 200 {object} OperationResponse{data=AdminLogsPage}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin logs","scope":"admin:read","effect":"read"}
// @Router /api/v1/automation/admin/logs [get]
func listAdminAppLogs(_ context.Context, _ identity, input map[string]string) (any, *operationError) {
	cursor := inputInt(input, "cursor")
	if cursor < 0 {
		return nil, invalidArguments(errors.New("cursor must be non-negative"))
	}
	limit := inputInt(input, "limit")
	if limit <= 0 {
		limit = defaultAdminLogsLimit
	}
	if limit > maxAdminLogsLimit {
		limit = maxAdminLogsLimit
	}
	if logger.GlobalRingBuffer == nil {
		return AdminLogsPage{Lines: []AdminLogLine{}}, nil
	}
	entries, hasMore := logger.GlobalRingBuffer.Query(cursor, limit)
	resp := AdminLogsPage{Lines: entries, HasMore: hasMore}
	if len(entries) > 0 {
		resp.NextCursor = entries[0].Index
	}
	return resp, nil
}

// @ID openflare_admin_audit
// @Summary List MCP and CLI automation audit logs
// @Description Paginate automation API/MCP call audit logs filtered by transport, operation ID, status code, or search term.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param page query integer false "Page number (1-based)" minimum(1) default(1)
// @Param page_size query integer false "Page size (1-100)" minimum(1) maximum(100) default(20)
// @Param transport query string false "Transport filter (cli or mcp)" Enums(cli,mcp)
// @Param operation query string false "Exact operation ID filter" maxlength(128)
// @Param status_code query integer false "HTTP status code filter" minimum(0) maximum(599)
// @Param replayed query boolean false "Filter by idempotency replay flag"
// @Param search query string false "Substring search on username, target_summary, or request_id" maxlength(128)
// @Param from query string false "Start time (RFC3339)" maxlength(64)
// @Param to query string false "End time (RFC3339)" maxlength(64)
// @Success 200 {object} OperationResponse{data=AdminAuditPage}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin audit","scope":"admin:read","effect":"read"}
// @Router /api/v1/automation/admin/audit [get]
func listAdminAuditLogs(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	page := inputInt(input, "page")
	if page <= 0 {
		page = 1
	}
	pageSize := inputInt(input, "page_size")
	if pageSize <= 0 {
		pageSize = defaultAuditPageSize
	}
	if pageSize > maxAuditPageSize {
		pageSize = maxAuditPageSize
	}
	query := store.AuditQuery{
		Page:      page,
		PageSize:  pageSize,
		Transport: strings.TrimSpace(input["transport"]),
		Operation: strings.TrimSpace(input["operation"]),
		Search:    strings.TrimSpace(input["search"]),
	}
	if rawStatus := strings.TrimSpace(input["status_code"]); rawStatus != "" {
		statusVal, err := strconv.Atoi(rawStatus)
		if err != nil || statusVal < 0 || statusVal > 599 {
			return nil, invalidArguments(errors.New("status_code must be between 0 and 599"))
		}
		query.Status = &statusVal
	}
	if rawReplayed := strings.TrimSpace(input["replayed"]); rawReplayed != "" {
		replayed, err := strconv.ParseBool(rawReplayed)
		if err != nil {
			return nil, invalidArguments(errors.New("replayed must be a boolean"))
		}
		query.Replayed = &replayed
	}
	if rawFrom := strings.TrimSpace(input["from"]); rawFrom != "" {
		t, err := time.Parse(time.RFC3339, rawFrom)
		if err != nil {
			return nil, invalidArguments(errors.New("from must be RFC3339"))
		}
		query.From = &t
	}
	if rawTo := strings.TrimSpace(input["to"]); rawTo != "" {
		t, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			return nil, invalidArguments(errors.New("to must be RFC3339"))
		}
		query.To = &t
	}
	res, err := listAudit(ctx, query)
	if err != nil {
		return nil, resourceFailure(ctx, "list automation audit logs", err)
	}
	return res, nil
}

// @ID openflare_admin_task_types
// @Summary List manually dispatchable asynchronous task types
// @Description Return metadata for registered background task types that permit administrator dispatch and scheduling (internal tasks excluded).
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=AdminTaskTypeList}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin task-types","scope":"admin:read","effect":"read"}
// @Router /api/v1/automation/admin/tasks/types [get]
func listAdminTaskTypes(_ context.Context, _ identity, _ map[string]string) (any, *operationError) {
	return AdminTaskTypeList{Results: infratask.GetDispatchableTasks()}, nil
}

// @ID openflare_admin_task_dispatch
// @Summary Dispatch a manual asynchronous background task
// @Description Validate the payload and enqueue an administrator-dispatchable asynchronous task (internal-only tasks are rejected).
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body AdminTaskDispatchBody true "Task type and optional payload"
// @Success 200 {object} OperationResponse{data=AdminTaskDispatchReceipt}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin task-dispatch","scope":"admin:write","effect":"write"}
// @Router /api/v1/automation/admin/tasks/dispatch [post]
func dispatchAdminTask(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body AdminTaskDispatchBody
	if err := decodeBodyFields("openflare_admin_task_dispatch", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	meta, ok := findAdminTaskMeta(body.TaskType)
	if !ok {
		return nil, invalidArguments(errors.New("task_type is unknown or not dispatchable"))
	}
	var payloadBytes []byte
	if strings.TrimSpace(body.Payload) != "" {
		payloadBytes = []byte(body.Payload)
	}
	validated, err := infratask.ValidateAndNormalizePayload(meta.AsynqTask, payloadBytes)
	if err != nil {
		return nil, invalidArguments(err)
	}
	taskID, err := infratask.DispatchTask(ctx, meta.Type, validated, "manual")
	if err != nil {
		return nil, operationFailed(ctx, "openflare_admin_task_dispatch", err)
	}
	return AdminTaskDispatchReceipt{TaskID: taskID, State: stateQueued}, nil
}

// @ID openflare_admin_task_executions
// @Summary List background task execution history
// @Description Query paginated background task execution records filtered by status or task_type.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param status query string false "Execution status filter" Enums(pending,running,succeeded,failed)
// @Param task_type query string false "Filter by task type" maxlength(64)
// @Param task_type_prefix query string false "Filter by task type prefix" maxlength(64)
// @Param page query integer false "Page number (1-based)" minimum(1) default(1)
// @Param page_size query integer false "Page size (1-100)" minimum(1) maximum(100) default(20)
// @Success 200 {object} OperationResponse{data=AdminTaskExecutionsPage}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin task-executions","scope":"admin:read","effect":"read"}
// @Router /api/v1/automation/admin/tasks/executions [get]
func listAdminTaskExecutions(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	page := inputInt(input, "page")
	if page <= 0 {
		page = 1
	}
	pageSize := inputInt(input, "page_size")
	if pageSize <= 0 {
		pageSize = defaultTaskExecPageSize
	}
	if pageSize > maxTaskExecPageSize {
		pageSize = maxTaskExecPageSize
	}
	taskType := strings.TrimSpace(input["task_type"])
	if taskType != "" {
		if meta := infratask.GetTaskMeta(taskType); meta != nil {
			taskType = meta.AsynqTask
		}
	}
	items, total, err := infratask.ListTaskExecutions(ctx, model.ListTaskExecutionsRequest{
		Status:         strings.TrimSpace(input["status"]),
		TaskType:       taskType,
		TaskTypePrefix: strings.TrimSpace(input["task_type_prefix"]),
		Page:           page,
		PageSize:       pageSize,
	})
	if err != nil {
		return nil, operationFailed(ctx, "openflare_admin_task_executions", err)
	}
	return AdminTaskExecutionsPage{Items: items, Total: total, Page: page, PageSize: pageSize}, nil
}

// @ID openflare_admin_task_execution_get
// @Summary Get a task execution record
// @Description Return execution status, logs, payload, and duration for one background task execution ID.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param execution_id path string true "Decimal task execution ID"
// @Success 200 {object} OperationResponse{data=AdminTaskExecution}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"admin task-get","scope":"admin:read","effect":"read","parameters":{"execution_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/admin/tasks/executions/{execution_id} [get]
func getAdminTaskExecution(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := parsePositiveUint64Param(input, "execution_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	exec, err := infratask.GetTaskExecutionByID(ctx, id)
	if err != nil {
		return nil, &operationError{http.StatusNotFound, errCodeNotFound, "The requested task execution record does not exist."}
	}
	return exec, nil
}

// @ID openflare_admin_task_retry
// @Summary Retry a failed or finished task execution
// @Description Enqueue a retry for a retryable non-internal background task execution.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param execution_id path string true "Decimal task execution ID"
// @Success 200 {object} OperationResponse{data=AdminTaskDispatchReceipt}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"admin task-retry","scope":"admin:write","effect":"write","parameters":{"execution_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/admin/tasks/executions/{execution_id}/retry [post]
func retryAdminTaskExecution(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := parsePositiveUint64Param(input, "execution_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	exec, err := infratask.GetTaskExecutionByID(ctx, id)
	if err != nil {
		return nil, &operationError{http.StatusNotFound, errCodeNotFound, "The requested task execution record does not exist."}
	}
	if isInternalTaskType(exec.TaskType) {
		return nil, invalidArguments(errors.New("internal task executions cannot be retried via automation"))
	}
	newTaskID, err := infratask.RetryTask(ctx, id)
	if err != nil {
		var retryErr *infratask.RetryError
		if errors.As(err, &retryErr) {
			if retryErr.NotFound {
				return nil, &operationError{http.StatusNotFound, errCodeNotFound, retryErr.Error()}
			}
			return nil, invalidArguments(retryErr)
		}
		return nil, operationFailed(ctx, "openflare_admin_task_retry", err)
	}
	return AdminTaskDispatchReceipt{TaskID: newTaskID, State: stateQueued}, nil
}

// @ID openflare_admin_schedules
// @Summary List configurable task schedules
// @Description Return user-manageable cron task schedules (internal system schedules excluded).
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=AdminScheduleList}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin schedules","scope":"admin:read","effect":"read"}
// @Router /api/v1/automation/admin/tasks/schedules [get]
func listAdminSchedules(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	schedules, err := infratask.ListSchedules(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "openflare_admin_schedules", err)
	}
	visible := make([]AdminSchedule, 0, len(schedules))
	for _, s := range schedules {
		if isInternalTaskType(s.TaskType) {
			continue
		}
		visible = append(visible, s)
	}
	return AdminScheduleList{Results: visible}, nil
}

func validateAdminScheduleBody(body AdminScheduleBody) ([]byte, string, error) {
	if _, err := cron.ParseStandard(strings.TrimSpace(body.Cron)); err != nil {
		return nil, "", errors.New("invalid cron expression")
	}
	meta, ok := findAdminTaskMeta(body.TaskType)
	if !ok {
		return nil, "", errors.New("task_type is unknown or internal-only")
	}
	var payloadBytes []byte
	if strings.TrimSpace(body.Payload) != "" {
		payloadBytes = []byte(body.Payload)
	}
	validated, err := infratask.ValidateAndNormalizePayload(meta.AsynqTask, payloadBytes)
	if err != nil {
		return nil, "", err
	}
	return validated, meta.Type, nil
}

// @ID openflare_admin_schedule_create
// @Summary Create a scheduled background task
// @Description Create a cron schedule for a dispatchable non-internal task and hot-reload the scheduler.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body AdminScheduleBody true "Cron schedule configuration"
// @Success 200 {object} OperationResponse{data=AdminSchedule}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"admin schedule-create","scope":"admin:write","effect":"write"}
// @Router /api/v1/automation/admin/tasks/schedules [post]
func createAdminSchedule(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body AdminScheduleBody
	if err := decodeBodyFields("openflare_admin_schedule_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	validated, taskType, err := validateAdminScheduleBody(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	hideSuccess := false
	if body.HideSuccessLog != nil {
		hideSuccess = *body.HideSuccessLog
	}
	schedule := &model.Schedule{
		Name:           strings.TrimSpace(body.Name),
		TaskType:       taskType,
		Cron:           strings.TrimSpace(body.Cron),
		Payload:        string(validated),
		IsActive:       *body.IsActive,
		HideSuccessLog: hideSuccess,
	}
	if err := infratask.CreateSchedule(ctx, schedule); err != nil {
		return nil, operationFailed(ctx, "openflare_admin_schedule_create", err)
	}
	if err := scheduler.ReloadScheduler(context.WithoutCancel(ctx)); err != nil {
		logger.ErrorF(ctx, "Reload scheduler after automation create: %v", err)
	}
	return schedule, nil
}

// @ID openflare_admin_schedule_update
// @Summary Update a scheduled background task
// @Description Update cron expression, payload, or active flag of a non-internal task schedule and hot-reload the scheduler.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param schedule_id path string true "Decimal schedule ID"
// @Param body body AdminScheduleBody true "Updated cron schedule configuration"
// @Success 200 {object} OperationResponse{data=AdminSchedule}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"admin schedule-update","scope":"admin:write","effect":"write","parameters":{"schedule_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/admin/tasks/schedules/{schedule_id} [patch]
func updateAdminSchedule(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := parsePositiveUint64Param(input, "schedule_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body AdminScheduleBody
	if err := decodeBodyFields("openflare_admin_schedule_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	schedule, err := infratask.GetScheduleByID(ctx, id)
	if err != nil {
		return nil, &operationError{http.StatusNotFound, errCodeNotFound, "The requested schedule does not exist."}
	}
	if isInternalTaskType(schedule.TaskType) {
		return nil, invalidArguments(errors.New("internal schedules cannot be modified via automation"))
	}
	validated, taskType, err := validateAdminScheduleBody(body)
	if err != nil {
		return nil, invalidArguments(err)
	}
	schedule.Name = strings.TrimSpace(body.Name)
	schedule.TaskType = taskType
	schedule.Cron = strings.TrimSpace(body.Cron)
	schedule.Payload = string(validated)
	schedule.IsActive = *body.IsActive
	if body.HideSuccessLog != nil {
		schedule.HideSuccessLog = *body.HideSuccessLog
	}
	if err := infratask.UpdateSchedule(ctx, schedule); err != nil {
		return nil, operationFailed(ctx, "openflare_admin_schedule_update", err)
	}
	if err := scheduler.ReloadScheduler(context.WithoutCancel(ctx)); err != nil {
		logger.ErrorF(ctx, "Reload scheduler after automation update: %v", err)
	}
	return schedule, nil
}

// @ID openflare_admin_schedule_delete
// @Summary Delete a scheduled background task
// @Description Remove a non-internal dynamic cron schedule and hot-reload the scheduler.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param schedule_id path string true "Decimal schedule ID"
// @Success 200 {object} OperationResponse{data=PlatformActionState}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"admin schedule-delete","scope":"admin:write","effect":"write","parameters":{"schedule_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/admin/tasks/schedules/{schedule_id} [delete]
func deleteAdminSchedule(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := parsePositiveUint64Param(input, "schedule_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	schedule, err := infratask.GetScheduleByID(ctx, id)
	if err != nil {
		return nil, &operationError{http.StatusNotFound, errCodeNotFound, "The requested schedule does not exist."}
	}
	if isInternalTaskType(schedule.TaskType) {
		return nil, invalidArguments(errors.New("internal schedules cannot be deleted via automation"))
	}
	if err := infratask.DeleteSchedule(ctx, id); err != nil {
		return nil, operationFailed(ctx, "openflare_admin_schedule_delete", err)
	}
	if err := scheduler.ReloadScheduler(context.WithoutCancel(ctx)); err != nil {
		logger.ErrorF(ctx, "Reload scheduler after automation delete: %v", err)
	}
	return PlatformActionState{TargetID: strconv.FormatUint(id, 10), State: stateDeleted}, nil
}
