// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"errors"
	"strings"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	agentTokenHeader           = "X-Agent-Token" //nolint:gosec // HTTP header name, not a credential value
	agentNodeContextKey        = "agent_node"
	agentQuarantinedHeader     = "X-OpenFlare-Quarantined"
	agentQuarantinedHeaderTrue = "true"
	agentAuthErrorHeader       = "X-OpenFlare-Auth-Error"
	agentAuthErrorInvalidToken = "invalid_token"
)

// Auth validates X-Agent-Token against of_nodes.access_token.
func Auth() gin.HandlerFunc {
	return authenticateAgent(false)
}

// ComputeAuth authorizes public Edge agents and private compute agents for compute operations.
func ComputeAuth() gin.HandlerFunc {
	return authenticateAgent(true)
}

func authenticateAgent(allowCompute bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := strings.TrimSpace(c.GetHeader(agentTokenHeader))
		if token == "" {
			c.Header(agentAuthErrorHeader, agentAuthErrorInvalidToken)
			response.AbortUnauthorized(c, errInvalidAgentToken)
			return
		}
		node, err := AuthenticateAccessToken(c.Request.Context(), token)
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				logger.ErrorF(c.Request.Context(), "[Agent] authenticate token failed: %v", err)
				response.AbortInternal(c, errAgentOperationFailed)
				return
			}
			c.Header(agentAuthErrorHeader, agentAuthErrorInvalidToken)
			response.AbortUnauthorized(c, errInvalidAgentToken)
			return
		}
		computeNode := allowCompute && node.NodeType == cpnode.OpenFlareComputeNodeType
		if node.Engine != enginePingora || (node.NodeType != nodeTypeEdge && !computeNode) {
			response.AbortForbidden(c, errPingoraNodeRequired)
			return
		}
		if node.IsQuarantined() {
			c.Header(agentQuarantinedHeader, agentQuarantinedHeaderTrue)
			response.AbortForbidden(c, errNodeQuarantined)
			return
		}
		c.Set(agentNodeContextKey, node)
		c.Next()
	}
}

// RegisterAuth accepts either a node access token or the global discovery token.
func RegisterAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		token := strings.TrimSpace(c.GetHeader(agentTokenHeader))
		if token != "" {
			node, err := AuthenticateAccessToken(c.Request.Context(), token)
			if err == nil {
				c.Set(agentNodeContextKey, node)
				c.Next()
				return
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				logger.ErrorF(c.Request.Context(), "[Agent] authenticate registration token failed: %v", err)
				response.AbortInternal(c, errAgentOperationFailed)
				return
			}
		}
		if err := ValidateDiscoveryToken(c.Request.Context(), token); err != nil {
			if IsAgentValidationError(err) {
				response.AbortUnauthorized(c, errInvalidDiscoveryToken)
				return
			}
			logger.ErrorF(c.Request.Context(), "[Agent] validate discovery token failed: %v", err)
			response.AbortInternal(c, errAgentOperationFailed)
			return
		}
		c.Set("discovery_enabled", true)
		c.Next()
	}
}

// NodeFromContext returns the authenticated agent node.
func NodeFromContext(c *gin.Context) (*cpnode.OpenFlareNode, bool) {
	value, ok := c.Get(agentNodeContextKey)
	if !ok {
		return nil, false
	}
	node, ok := value.(*cpnode.OpenFlareNode)
	return node, ok
}
