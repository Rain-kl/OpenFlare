// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package smartdns

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"

	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	dnsInstanceContextKey    = "smartdns_instance"
	dnsAuthErrorHeader       = "X-OpenFlare-DNS-Auth-Error"
	dnsAuthErrorInvalidToken = "invalid_token"
	dnsQuarantinedHeader     = "X-OpenFlare-Quarantined"
	dnsQuarantinedHeaderTrue = "true"
)

// DNSInstanceRegisterAuth authenticates standalone openflare-dns self-registration via discovery token or existing access token.
func DNSInstanceRegisterAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		accessTok := extractDNSToken(c, protocol.HeaderDNSToken)
		if accessTok != "" {
			inst, err := cpdns.AuthenticateInstance(ctx, accessTok)
			if err == nil {
				if inst.IsQuarantined() {
					c.Header(dnsQuarantinedHeader, dnsQuarantinedHeaderTrue)
					response.AbortForbidden(c, errInstanceQuarantined)
					return
				}
				c.Set(dnsInstanceContextKey, inst)
				c.Next()
				return
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				logger.ErrorF(ctx, "[SmartDNS] authenticate registration instance failed: %v", err)
			}
		}

		discoveryTok := extractDNSToken(c, protocol.HeaderDNSDiscoveryToken)
		if discoveryTok == "" {
			discoveryTok = accessTok
		}
		if err := validateDiscoveryToken(ctx, discoveryTok); err != nil {
			response.AbortUnauthorized(c, errDiscoveryTokenInvalid)
			return
		}
		c.Next()
	}
}

// DNSInstanceAuth authenticates ongoing heartbeat, snapshot pull, and WebSocket requests from a registered SmartDNS instance.
func DNSInstanceAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		token := extractDNSToken(c, protocol.HeaderDNSToken)
		if token == "" {
			c.Header(dnsAuthErrorHeader, dnsAuthErrorInvalidToken)
			response.AbortUnauthorized(c, errTokenInvalid)
			return
		}
		inst, err := cpdns.AuthenticateInstance(ctx, token)
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				logger.ErrorF(ctx, "[SmartDNS] authenticate instance failed: %v", err)
				response.AbortInternal(c, errTokenInvalid)
				return
			}
			c.Header(dnsAuthErrorHeader, dnsAuthErrorInvalidToken)
			response.AbortUnauthorized(c, errTokenInvalid)
			return
		}
		if inst.IsQuarantined() {
			c.Header(dnsQuarantinedHeader, dnsQuarantinedHeaderTrue)
			response.AbortForbidden(c, errInstanceQuarantined)
			return
		}
		c.Set(dnsInstanceContextKey, inst)
		c.Next()
	}
}

// InstanceFromContext returns the authenticated SmartDNS instance from Gin context.
func InstanceFromContext(c *gin.Context) (*cpdns.InstanceSession, bool) {
	v, ok := c.Get(dnsInstanceContextKey)
	if !ok {
		return nil, false
	}
	inst, ok := v.(*cpdns.InstanceSession)
	return inst, ok
}

func extractDNSToken(c *gin.Context, header string) string {
	if val := strings.TrimSpace(c.GetHeader(header)); val != "" {
		return val
	}
	if auth := strings.TrimSpace(c.GetHeader("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			return strings.TrimSpace(auth[7:])
		}
	}
	if q := strings.TrimSpace(c.Query("token")); q != "" {
		return q
	}
	return ""
}

func validateDiscoveryToken(ctx context.Context, provided string) error {
	trimmed := strings.TrimSpace(provided)
	if trimmed == "" {
		return errors.New(errDiscoveryTokenInvalid)
	}
	expected, err := ensureSmartDNSDiscoveryToken(ctx)
	if err != nil || strings.TrimSpace(expected) == "" {
		return errors.New(errDiscoveryTokenInvalid)
	}
	if subtle.ConstantTimeCompare([]byte(trimmed), []byte(expected)) != 1 {
		return errors.New(errDiscoveryTokenInvalid)
	}
	return nil
}
