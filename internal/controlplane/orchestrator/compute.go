// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package orchestrator coordinates cross-domain control-plane mutations that span multiple module boundaries.
package orchestrator

import (
	"context"

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	_ "github.com/Rain-kl/OpenFlare/internal/shared/response" // Swagger response schema.
	"github.com/gin-gonic/gin"
)

// DeleteComputeProject removes an unbound Compute project while holding project write lock and checking site route references.
func DeleteComputeProject(ctx context.Context, ownerID uint64, projectID uint) error {
	return cpcompute.DeleteProjectWithRefCheck(ctx, ownerID, projectID, cpsite.CountRoutesByComputeProject)
}

// DeleteComputeProjectHandler removes an unbound project and its deployment history.
// @Summary 删除边缘计算应用
// @Tags openflare-compute
// @Produce json
// @Security SessionCookie
// @Security AccessTokenAuth
// @Param id path int true "项目 ID"
// @Success 200 {object} response.Any
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/compute/{id} [delete]
func DeleteComputeProjectHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	userID, ok := cpcompute.OperatorUserID(c)
	if !ok {
		return
	}
	cpcompute.Respond(c, nil, DeleteComputeProject(c.Request.Context(), userID, id))
}
