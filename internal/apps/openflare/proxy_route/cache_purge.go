// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package proxy_route

import (
	"context"
	"net/http"
	"strings"

	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/openflare/routeidentity"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// CachePurgeInput describes an operator-initiated active edge cache purge request.
type CachePurgeInput struct {
	Host   string `json:"host,omitempty"`
	Mode   string `json:"mode" binding:"required" enums:"site,prefix,url"`
	Target string `json:"target,omitempty"`
}

// CachePurgeResult confirms that an active edge cache purge command was broadcast.
type CachePurgeResult struct {
	Host            string `json:"host,omitempty"`
	RouteID         uint   `json:"route_id"`
	Mode            string `json:"mode"`
	Target          string `json:"target,omitempty"`
	RequestID       string `json:"request_id"`
	PurgeGeneration uint64 `json:"purge_generation,omitempty"`
}

func normalizeCachePurgeInput(input CachePurgeInput) (string, string, error) {
	mode := strings.ToLower(strings.TrimSpace(input.Mode))
	target := strings.TrimSpace(input.Target)
	switch mode {
	case protocol.CachePurgeModeSite:
		return mode, "", nil
	case protocol.CachePurgeModePrefix, protocol.CachePurgeModeURL:
		if target == "" {
			return "", "", badRequestError(errProxyRouteCachePurgeTargetReq)
		}
		if len(target) > maxCacheScopePathLength {
			return "", "", badRequestError(errProxyRouteCachePathTooLong)
		}
		if mode == protocol.CachePurgeModeURL {
			pathPart, _, _ := strings.Cut(target, "?")
			if !strings.HasPrefix(target, "/") || strings.Contains(target, "://") ||
				strings.Contains(target, "#") ||
				strings.ContainsAny(target, " \t\r\n") || hasPathTraversalSegment(pathPart) {
				return "", "", badRequestError(errProxyRouteCachePath)
			}
			return mode, target, nil
		}
		normalized, err := normalizeCacheScopePaths([]string{target}, true, errProxyRouteCachePurgeTargetReq)
		if err != nil {
			return "", "", err
		}
		return mode, normalized[0], nil
	default:
		return "", "", badRequestError(errProxyRouteCachePurgeMode)
	}
}

func purgeHost(raw string, domains []ZoneDomainView) (string, error) {
	if raw == "" {
		return "", nil
	}
	host, err := routeidentity.NormalizeDomain(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	if err == nil && !strings.HasPrefix(host, "*.") {
		_, suffix, _ := strings.Cut(host, ".")
		for _, binding := range domains {
			if strings.EqualFold(binding.Domain, host) || strings.EqualFold(binding.Domain, "*."+suffix) {
				return host, nil
			}
		}
	}
	return "", badRequestError(errProxyRouteCachePurgeHost)
}

// PurgeProxyRouteCache validates the purge scope and broadcasts an active cache purge event to edge nodes.
func PurgeProxyRouteCache(ctx context.Context, id uint, input CachePurgeInput) (*CachePurgeResult, error) {
	mode, target, err := normalizeCachePurgeInput(input)
	if err != nil {
		return nil, err
	}
	route, err := GetProxyRoute(ctx, id)
	if err != nil {
		return nil, err
	}
	host, err := purgeHost(input.Host, route.ZoneDomains)
	if err != nil {
		return nil, err
	}
	cmd := protocol.CachePurgeCommand{
		Host: host, RouteID: uint64(id), Mode: mode, Target: target, RequestID: uuid.NewString(),
	}
	cmd.Generation, err = cpsite.RecordCachePurge(ctx, cmd)
	if err != nil {
		return nil, err
	}
	logger.InfoF(ctx, "[ProxyRoute] active cache purge route_id=%d mode=%s request_id=%s purge_generation=%d", id, mode, cmd.RequestID, cmd.Generation)
	listener.EmitEdgeCachePurgeRequested(ctx, listener.EdgeCachePurgeRequested{Command: cmd})
	return &CachePurgeResult{
		Host:            host,
		RouteID:         id,
		Mode:            mode,
		Target:          target,
		RequestID:       cmd.RequestID,
		PurgeGeneration: cmd.Generation,
	}, nil
}

// PurgeProxyRouteCacheHandler 主动清理指定站点的边缘缓存。
// @Summary 清理代理规则边缘缓存
// @Description 按全站、路径前缀或精确 URL 清理缓存，可用 host 限定单个已绑定的具体域名，省略时覆盖规则下全部域名。需要管理员权限
// @ID proxyRoutePurgeCache
// @Tags openflare-proxy-route
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "代理规则 ID"
// @Param body body proxy_route.CachePurgeInput true "缓存清理参数"
// @Success 200 {object} response.Any{data=proxy_route.CachePurgeResult} "已下发清理指令"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或规则不存在"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/d/proxy-routes/{id}/cache/purge [post]
func PurgeProxyRouteCacheHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input CachePurgeInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	result, err := PurgeProxyRouteCache(c.Request.Context(), id, input)
	if handleLogicError(c, err) {
		return
	}
	c.JSON(http.StatusOK, response.OK(result))
}
