// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"errors"
	"net/http"

	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

const (
	errInstanceQuarantined     = cpdns.InstanceQuarantinedMessage
	errTokenInvalid            = cpdns.InstanceTokenInvalidMessage
	errDiscoveryTokenInvalid   = "invalid DNS discovery token" //nolint:gosec // user-facing error message, not a credential
	errSimulatorDomainInvalid  = "valid domain is required for DNS resolution simulation"
	errSimulatorIPInvalid      = "valid IPv4 or IPv6 client address is required"
	errSimulatorQTypeInvalid   = "only A, AAAA and CNAME record types are supported for simulation"
	errSimulatorEmptyResponse  = "openflare-dns returned an empty simulation response"
	errSettingsInvalid         = "invalid SmartDNS configuration parameters"
	errDelegationDomainInvalid = "invalid global delegation domain format"
	errOverviewQueryFailed     = "failed to load SmartDNS overview statistics"
	errListInstancesFailed     = "failed to list DNS instances"
	errCreateInstanceFailed    = "failed to create DNS instance"
	errUpdateInstanceFailed    = "failed to update DNS instance"
	errDeleteInstanceFailed    = "failed to delete DNS instance"
	errListPoliciesFailed      = "failed to list DNS policies"
	errGetPolicyFailed         = "failed to load DNS policy details"
	errCreatePolicyFailed      = "failed to create DNS policy"
	errUpdatePolicyFailed      = "failed to update DNS policy"
	errDeletePolicyFailed      = "failed to delete DNS policy"
	errGetSettingsFailed       = "failed to load SmartDNS settings"
	errSaveSettingsFailed      = "failed to save SmartDNS settings"
	errVerifyDelegationFailed  = "failed to verify DNS delegation status"
	errHeartbeatFailed         = "failed to record DNS instance heartbeat"
	errSnapshotLoadFailed      = "failed to generate SmartDNS runtime snapshot"
)

type logicError struct {
	status int
	msg    string
}

func (e *logicError) Error() string {
	return e.msg
}

func (e *logicError) StatusCode() int {
	return e.status
}

func newLogicError(status int, msg string) error {
	return &logicError{status: status, msg: msg}
}

func abortSmartDNSError(c *gin.Context, err error, internalMsg string) {
	ctx := c.Request.Context()
	var le interface {
		error
		StatusCode() int
	}
	if errors.As(err, &le) {
		switch le.StatusCode() {
		case http.StatusBadRequest:
			response.AbortBadRequest(c, le.Error())
		case http.StatusUnauthorized:
			response.AbortUnauthorized(c, le.Error())
		case http.StatusForbidden:
			response.AbortForbidden(c, le.Error())
		case http.StatusNotFound:
			response.AbortNotFound(c, le.Error())
		case http.StatusConflict:
			response.AbortConflict(c, le.Error())
		case http.StatusServiceUnavailable, http.StatusBadGateway:
			response.AbortWithError(c, le.StatusCode(), le.Error())
		default:
			response.AbortInternal(c, le.Error())
		}
		return
	}
	logger.ErrorF(ctx, "%s: %v", internalMsg, err)
	response.AbortInternal(c, internalMsg)
}
