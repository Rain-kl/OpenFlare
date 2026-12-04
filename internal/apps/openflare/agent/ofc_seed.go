// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

const (
	archiveSeedLease             = 60 * time.Second
	maxSeedArchiveBytes          = 16 << 20
	errOFCArchiveSeedUnavailable = "ofcArchiveSeedUnavailable"
)

type archiveSeedResponse struct {
	Granted bool `json:"granted"`
}

// ClaimOFCArchiveSeedHandler coordinates background Pages archive prewarming.
// @Summary 申请 Pages 整包区域预热租约
// @Tags openflare-agent
// @Produce json
// @Security AgentTokenAuth
// @Param project_id path int true "Pages 项目 ID"
// @Param deployment_id path int true "当前部署 ID"
// @Param If-Match header string true "OFPD 文件 SHA-256 强 ETag"
// @Success 200 {object} response.Any{data=agent.archiveSeedResponse} "是否获得整包预热租约"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "Token 无效"
// @Failure 403 {object} response.Any "节点或项目不在授权范围"
// @Failure 404 {object} response.Any "部署产物不可用"
// @Failure 412 {object} response.Any "版本校验失败"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/agent/pages/projects/{project_id}/deployments/{deployment_id}/ofpd/seed-lease [post]
func ClaimOFCArchiveSeedHandler(c *gin.Context) {
	node, ok := NodeFromContext(c)
	if !ok || !ofcEligible(node) || node.OFCPeerPort == 0 {
		response.AbortForbidden(c, errOFCArchiveSeedUnavailable)
		return
	}
	projectID, ok := pagesUintParam(c, "project_id")
	if !ok {
		return
	}
	deploymentID, ok := pagesUintParam(c, "deployment_id")
	if !ok {
		return
	}
	ctx := db.WithPrimaryReads(c.Request.Context())
	if !allowPagesProject(ctx, c, projectID) {
		return
	}
	granted, err := claimOFCArchiveSeed(ctx, node, projectID, deploymentID, c.GetHeader("If-Match"))
	switch {
	case errors.Is(err, pages.ErrOFPDUnavailable):
		response.AbortNotFound(c, errPagesDeliveryUnavailable)
	case errors.Is(err, pages.ErrPackageVersionMismatch):
		response.AbortWithError(c, http.StatusPreconditionFailed, errPagesPackageVersionMismatch)
	default:
		if !abortAgentErrorWithContext(ctx, c, err) {
			c.Header("Cache-Control", "private, no-store")
			c.JSON(http.StatusOK, response.OK(archiveSeedResponse{Granted: granted}))
		}
	}
}

func claimOFCArchiveSeed(ctx context.Context, node *model.OpenFlareNode, projectID, deploymentID uint, etag string) (bool, error) {
	descriptor, err := pages.ActiveOFPDDescriptor(ctx, projectID, deploymentID)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(etag) != strconv.Quote(descriptor.Hash) {
		return false, pages.ErrPackageVersionMismatch
	}
	if descriptor.Size > maxSeedArchiveBytes {
		return false, nil
	}
	return cpnode.ClaimOFCArchiveSeed(ctx, node.OFCScope().Key(), deploymentID, archiveSeedLease)
}
