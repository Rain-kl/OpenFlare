// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/origin"
)

// OriginSummary describes a shared origin pool entry without secrets.
type OriginSummary struct {
	OriginID   string `json:"origin_id"`
	Name       string `json:"name"`
	Address    string `json:"address"`
	Remark     string `json:"remark"`
	RouteCount int64  `json:"route_count"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// OriginRouteSummary summarizes one proxy route referencing an origin.
type OriginRouteSummary struct {
	SiteID    string `json:"site_id"`
	Domain    string `json:"domain"`
	OriginURL string `json:"origin_url"`
	Enabled   bool   `json:"enabled"`
	UpdatedAt string `json:"updated_at"`
}

// OriginDetail describes an origin and its referencing sites.
type OriginDetail struct {
	Origin OriginSummary        `json:"origin"`
	Routes []OriginRouteSummary `json:"routes"`
}

// OriginList wraps shared origin pool entries and optional single-origin detail.
type OriginList struct {
	Results []OriginSummary `json:"results"`
	Detail  *OriginDetail   `json:"detail,omitempty"`
}

// OriginWriteResult confirms a saved origin pool entry.
type OriginWriteResult struct {
	Origin OriginSummary `json:"origin"`
	State  string        `json:"state"`
}

// OriginDeleted confirms removal of an unused origin pool entry.
type OriginDeleted struct {
	OriginID string `json:"origin_id"`
	State    string `json:"state"`
}

// OriginSaveBody defines create or update fields for a shared origin.
type OriginSaveBody struct {
	// Optional decimal origin ID; omit to create a new shared origin or supply to update an existing one.
	OriginID string `json:"origin_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Display name for the shared origin.
	Name string `json:"name" maxLength:"128"`
	// Origin host or host:port address, without scheme or path.
	Address string `json:"address" binding:"required" minLength:"1" maxLength:"255"`
	// Optional operator note.
	Remark string `json:"remark" maxLength:"500"`
}

func registerOriginBindings(handlers map[string]operationFunc) {
	handlers["openflare_origin_list"] = listOrigins
	handlers["openflare_origin_save"] = saveOrigin
	handlers["openflare_origin_delete"] = deleteOrigin
}

func summarizeOrigin(view origin.View) OriginSummary {
	return OriginSummary{
		OriginID: decimalID(view.ID), Name: view.Name, Address: view.Address,
		Remark: view.Remark, RouteCount: view.RouteCount, CreatedAt: view.CreatedAt, UpdatedAt: view.UpdatedAt,
	}
}

func originDetailResponse(ctx context.Context, id uint) (OriginDetail, error) {
	detail, err := origin.GetOriginDetail(ctx, id)
	if err != nil {
		return OriginDetail{}, err
	}
	routes := make([]OriginRouteSummary, 0, len(detail.Routes))
	for _, route := range detail.Routes {
		routes = append(routes, OriginRouteSummary{
			SiteID: decimalID(route.ID), Domain: route.Domain, OriginURL: route.OriginURL,
			Enabled: route.Enabled, UpdatedAt: route.UpdatedAt,
		})
	}
	return OriginDetail{Origin: summarizeOrigin(detail.View), Routes: routes}, nil
}

// @ID openflare_origin_list
// @Summary List shared origin pool entries or inspect one origin
// @Description Return configured shared origins with referencing site counts, or pass origin_id to include the referencing sites list.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param origin_id query string false "Optional decimal origin record ID for referencing site details"
// @Success 200 {object} OperationResponse{data=OriginList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"transports":["mcp"],"scope":"sites:read","effect":"read","parameters":{"origin_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/origins [get]
func listOrigins(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	originPtr, err := optionalRecordID(input, "origin_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if originPtr != nil {
		detail, err := originDetailResponse(ctx, *originPtr)
		if err != nil {
			return nil, resourceFailure(ctx, "get origin", err)
		}
		return OriginList{Results: []OriginSummary{detail.Origin}, Detail: &detail}, nil
	}
	items, err := origin.ListOrigins(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "list origins", err)
	}
	results := make([]OriginSummary, 0, len(items))
	for _, item := range items {
		results = append(results, summarizeOrigin(item))
	}
	return OriginList{Results: results}, nil
}

// @ID openflare_origin_save
// @Summary Create or update a shared origin pool entry
// @Description Register a reusable origin address, or supply origin_id to update an existing entry and cascade address changes to referencing proxy routes.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body OriginSaveBody true "Shared origin definition"
// @Success 200 {object} OperationResponse{data=OriginWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"transports":["mcp"],"scope":"sites:write","effect":"write"}
// @Router /api/v1/automation/origins [post]
func saveOrigin(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body OriginSaveBody
	if err := decodeBodyFields("openflare_origin_save", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	originInput := origin.Input{Name: body.Name, Address: body.Address, Remark: body.Remark}
	var savedID uint
	var fallback OriginSummary
	if body.OriginID != "" {
		id, parseErr := parseBodyID(body.OriginID, "origin_id")
		if parseErr != nil {
			return nil, invalidArguments(parseErr)
		}
		updated, err := origin.UpdateOrigin(ctx, id, originInput)
		if err != nil {
			return nil, resourceFailure(ctx, "save origin", err)
		}
		savedID = updated.ID
		fallback = OriginSummary{OriginID: decimalID(updated.ID), Name: updated.Name, Address: updated.Address, Remark: updated.Remark}
	} else {
		created, err := origin.CreateOrigin(ctx, originInput)
		if err != nil {
			return nil, resourceFailure(ctx, "save origin", err)
		}
		savedID = created.ID
		fallback = OriginSummary{OriginID: decimalID(created.ID), Name: created.Name, Address: created.Address, Remark: created.Remark}
	}
	detail, err := origin.GetOriginDetail(ctx, savedID)
	if err != nil {
		return OriginWriteResult{Origin: fallback, State: savedState}, nil
	}
	return OriginWriteResult{Origin: summarizeOrigin(detail.View), State: savedState}, nil
}

// @ID openflare_origin_delete
// @Summary Delete an unused shared origin pool entry
// @Description Remove a shared origin entry. Deletion fails if any proxy route still references it.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param origin_id path string true "Origin record ID from openflare_origin_list"
// @Success 200 {object} OperationResponse{data=OriginDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"transports":["mcp"],"scope":"sites:write","effect":"write","parameters":{"origin_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/origins/{origin_id} [delete]
func deleteOrigin(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "origin_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := origin.DeleteOrigin(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete origin", err)
	}
	return OriginDeleted{OriginID: decimalID(id), State: savedState}, nil
}
