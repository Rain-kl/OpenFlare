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

// OriginList wraps shared origin pool entries.
type OriginList struct {
	Results []OriginSummary `json:"results"`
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

// OriginBody defines create or update fields for a shared origin.
type OriginBody struct {
	// Display name for the shared origin.
	Name string `json:"name" maxLength:"128"`
	// Origin host or host:port address, without scheme or path.
	Address string `json:"address" binding:"required" minLength:"1" maxLength:"255"`
	// Optional operator note.
	Remark string `json:"remark" maxLength:"500"`
}

func registerOriginBindings(handlers map[string]operationFunc) {
	handlers["openflare_origin_list"] = listOrigins
	handlers["openflare_origin_get"] = getOrigin
	handlers["openflare_origin_create"] = createOrigin
	handlers["openflare_origin_update"] = updateOrigin
	handlers["openflare_origin_delete"] = deleteOrigin
}

func summarizeOrigin(view origin.View) OriginSummary {
	return OriginSummary{
		OriginID: decimalID(view.ID), Name: view.Name, Address: view.Address,
		Remark: view.Remark, RouteCount: view.RouteCount, CreatedAt: view.CreatedAt, UpdatedAt: view.UpdatedAt,
	}
}

// @ID openflare_origin_list
// @Summary List shared origin pool entries
// @Description Return configured shared origins with their addresses and referencing site counts.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=OriginList}
// @Failure 401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"origin list","scope":"sites:read","effect":"read"}
// @Router /api/v1/automation/origins [get]
func listOrigins(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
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

// @ID openflare_origin_get
// @Summary Get a shared origin and its referencing sites
// @Description Return one shared origin entry and the list of proxy routes referencing it. Pass origin_id from openflare_origin_list.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param origin_id path string true "Origin record ID from openflare_origin_list"
// @Success 200 {object} OperationResponse{data=OriginDetail}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"origin get","scope":"sites:read","effect":"read","parameters":{"origin_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/origins/{origin_id} [get]
func getOrigin(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "origin_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	detail, err := origin.GetOriginDetail(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get origin", err)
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

// @ID openflare_origin_create
// @Summary Create a shared origin pool entry
// @Description Register a reusable origin address that can be referenced by direct sites.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body OriginBody true "Shared origin definition"
// @Success 200 {object} OperationResponse{data=OriginWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"origin create","scope":"sites:write","effect":"write"}
// @Router /api/v1/automation/origins [post]
func createOrigin(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body OriginBody
	if err := decodeBodyFields("openflare_origin_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	created, err := origin.CreateOrigin(ctx, origin.Input{Name: body.Name, Address: body.Address, Remark: body.Remark})
	if err != nil {
		return nil, resourceFailure(ctx, "create origin", err)
	}
	detail, err := origin.GetOriginDetail(ctx, created.ID)
	if err != nil {
		return OriginWriteResult{Origin: OriginSummary{OriginID: decimalID(created.ID), Name: created.Name, Address: created.Address, Remark: created.Remark}, State: savedState}, nil
	}
	return OriginWriteResult{Origin: summarizeOrigin(detail.View), State: savedState}, nil
}

// @ID openflare_origin_update
// @Summary Update a shared origin pool entry
// @Description Update the name, address, or remark of a shared origin. Updating the address cascades to referencing proxy routes.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param origin_id path string true "Origin record ID from openflare_origin_list"
// @Param body body OriginBody true "Updated shared origin definition"
// @Success 200 {object} OperationResponse{data=OriginWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"origin update","scope":"sites:write","effect":"write","parameters":{"origin_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/origins/{origin_id} [patch]
func updateOrigin(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "origin_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body OriginBody
	if err := decodeBodyFields("openflare_origin_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	updated, err := origin.UpdateOrigin(ctx, id, origin.Input{Name: body.Name, Address: body.Address, Remark: body.Remark})
	if err != nil {
		return nil, resourceFailure(ctx, "update origin", err)
	}
	detail, err := origin.GetOriginDetail(ctx, updated.ID)
	if err != nil {
		return OriginWriteResult{Origin: OriginSummary{OriginID: decimalID(updated.ID), Name: updated.Name, Address: updated.Address, Remark: updated.Remark}, State: savedState}, nil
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
// @x-automation {"cli":"origin delete","scope":"sites:write","effect":"write","parameters":{"origin_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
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
