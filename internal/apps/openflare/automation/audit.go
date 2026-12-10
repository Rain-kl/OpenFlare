// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/automation/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/Rain-kl/OpenFlare/internal/openflare/routeidentity"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	auditRetention = 30 * 24 * time.Hour
	errAuditQuery  = "invalidAutomationAuditQuery"
	errAuditLoad   = "automationAuditLoadFailed"
	transportCLI   = "cli"
	transportMCP   = "mcp"
)

type operationCall struct {
	operation binding
	actor     identity
	site      instance
	transport string
	clientIP  string
	requestID string
}

func (call operationCall) execute(ctx context.Context, input map[string]string, key string, failure *operationError) (result any, replayed bool, rejected *operationError) {
	entry := call.auditEntry()
	write := call.operation.Effect == automationcontract.EffectWrite
	if write && key != "" {
		entry.KeyHash = digest(key)
	}
	defer func() {
		status := "OK"
		if rejected != nil {
			status = rejected.Code
		}
		logger.InfoF(ctx, "Automation operation=%s user_id=%d grant_id=%s result=%s", call.operation.ID, call.actor.userID, call.actor.grantID, status)
		if write || rejected != nil {
			finishAudit(ctx, entry, replayed, rejected)
		}
	}()
	if failure != nil {
		return nil, false, failure
	}
	if !call.operation.permitted(call.actor) {
		return nil, false, &operationError{http.StatusForbidden, "INSUFFICIENT_SCOPE", "The grant does not permit this operation."}
	}
	if err := call.operation.Validate(input); err != nil {
		return nil, false, invalidArguments(err)
	}
	if write {
		entry.TargetSummary = auditTarget(input)
		if key != "" {
			return call.keyedWrite(ctx, input, key, entry)
		}
		saveAudit(ctx, entry)
	}
	result, rejected = call.operation.runValidated(ctx, call.actor, input)
	return result, false, rejected
}

func (call operationCall) auditEntry() store.AuditEntry {
	path := call.operation.Path
	method := call.operation.Method
	if call.transport == transportMCP {
		path, method = automationcontract.MCPPath, http.MethodPost
	}
	entry := store.AuditEntry{
		RequestID: call.requestID, UserID: call.actor.userID, Username: call.actor.username,
		GrantID: call.actor.grantID, Transport: call.transport, OperationID: call.operation.ID,
		Effect: call.operation.Effect, Method: method, Path: path, CreatedAt: time.Now().UTC(),
	}
	if ip := net.ParseIP(call.clientIP); ip != nil {
		entry.ClientIP = ip.String()
	}
	return entry
}

func auditTarget(input map[string]string) string {
	var fields []string
	for _, field := range []string{"site_id", "zone_id", "domain_record_id", paramCertificateID, "policy_id", "flow_id", paramGroupID, "task_id"} {
		if id, err := strconv.ParseUint(input[field], 10, 63); err == nil && id > 0 {
			fields = append(fields, field+"="+strconv.FormatUint(id, 10))
		}
	}
	for _, field := range []string{"root_domain", "hostname"} {
		if host, err := routeidentity.NormalizeDomain(input[field]); err == nil {
			fields = append(fields, field+"="+host)
		}
	}
	return strings.Join(fields, ", ")
}

func finishAudit(ctx context.Context, entry store.AuditEntry, replayed bool, failure *operationError) {
	entry.IdempotentReplayed = replayed
	entry.StatusCode = http.StatusOK
	if failure != nil {
		entry.StatusCode, entry.ErrorCode = failure.Status, failure.Code
	}
	entry.DurationMS = time.Since(entry.CreatedAt).Milliseconds()
	saveAudit(ctx, entry)
}

func saveAudit(ctx context.Context, entry store.AuditEntry) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), historyWriteTimeout)
	defer cancel()
	if err := store.SaveAudit(ctx, entry); err != nil {
		logger.ErrorF(ctx, "Automation request_id=%s save audit record: %v", entry.RequestID, err)
	}
}

func listAudit(ctx context.Context, query store.AuditQuery) (store.AuditPage, error) {
	if query.Page == 0 {
		query.Page = 1
	}
	if query.PageSize == 0 {
		query.PageSize = 20
	}
	return store.ListAudit(ctx, query, time.Now().UTC().Add(-auditRetention))
}

// @Summary List automation audit records
// @Tags admin-automation
// @Produce json
// @Security SessionCookie
// @Param page query integer false "Page number" minimum(1) maximum(1000000) default(1)
// @Param page_size query integer false "Page size" minimum(1) maximum(100) default(20)
// @Param transport query string false "Transport" Enums(cli,mcp)
// @Param operation query string false "Operation identifier"
// @Param status_code query integer false "HTTP-equivalent status (0 if no outcome has been recorded)"
// @Param replayed query boolean false "Idempotent replay"
// @Param search query string false "Username, request ID, target record ID or error code"
// @Param from query string false "Inclusive start (RFC 3339)"
// @Param to query string false "Inclusive end (RFC 3339)"
// @Success 200 {object} response.Any{data=store.AuditPage}
// @Failure 400,401,403,500 {object} response.Any
// @Router /api/v1/admin/automation/audit-logs [get]
func getAutomationAudit(c *gin.Context) {
	if _, ok := adminSettingsSession(c); !ok {
		return
	}
	var query store.AuditQuery
	if err := c.ShouldBindQuery(&query); err != nil || query.From != nil && query.To != nil && query.From.After(*query.To) {
		response.AbortBadRequest(c, errAuditQuery)
		return
	}
	page, err := listAudit(c.Request.Context(), query)
	if err != nil {
		settingsError(c, errAuditLoad, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(page))
}
