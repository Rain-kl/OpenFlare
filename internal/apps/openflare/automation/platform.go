// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/automation/internal/store"
)

const (
	defaultAuditPageSize = 20
	maxAuditPageSize     = 100
	maxHTTPStatusCode    = 599
)

// AdminAuditPage aliases store.AuditPage for Swagger documentation resolution.
type AdminAuditPage = store.AuditPage

func registerPlatformBindings(handlers map[string]operationFunc) {
	handlers["openflare_admin_audit"] = listAdminAuditLogs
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
// @x-automation {"transports":["mcp"],"scope":"admin:read","effect":"read"}
// @Router /api/v1/automation/admin/audit [get]
func listAdminAuditLogs(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	page := max(1, inputInt(input, "page"))
	pageSize := inputInt(input, "page_size")
	if pageSize <= 0 {
		pageSize = defaultAuditPageSize
	}
	pageSize = min(pageSize, maxAuditPageSize)
	query := store.AuditQuery{
		Page:      page,
		PageSize:  pageSize,
		Transport: strings.TrimSpace(input["transport"]),
		Operation: strings.TrimSpace(input["operation"]),
		Search:    strings.TrimSpace(input["search"]),
	}
	if err := applyAuditFilters(input, &query); err != nil {
		return nil, invalidArguments(err)
	}
	res, err := listAudit(ctx, query)
	if err != nil {
		return nil, resourceFailure(ctx, "list automation audit logs", err)
	}
	return res, nil
}

func applyAuditFilters(input map[string]string, query *store.AuditQuery) error {
	if rawStatus := strings.TrimSpace(input["status_code"]); rawStatus != "" {
		statusVal, err := strconv.Atoi(rawStatus)
		if err != nil || statusVal < 0 || statusVal > maxHTTPStatusCode {
			return errors.New("status_code must be between 0 and 599")
		}
		query.Status = &statusVal
	}
	if rawReplayed := strings.TrimSpace(input["replayed"]); rawReplayed != "" {
		replayed, err := strconv.ParseBool(rawReplayed)
		if err != nil {
			return errors.New("replayed must be a boolean")
		}
		query.Replayed = &replayed
	}
	if rawFrom := strings.TrimSpace(input["from"]); rawFrom != "" {
		t, err := time.Parse(time.RFC3339, rawFrom)
		if err != nil {
			return errors.New("from must be RFC3339")
		}
		query.From = &t
	}
	if rawTo := strings.TrimSpace(input["to"]); rawTo != "" {
		t, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			return errors.New("to must be RFC3339")
		}
		query.To = &t
	}
	return nil
}
