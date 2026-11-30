// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"errors"
	"net/http"
)

const (
	errInvalidEdgeSnapshotDigest     = "published edge snapshot checksum does not match"
	errMissingAgentToken             = "missing agent token"                                  //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errInvalidAgentToken             = "Operation not authorized: invalid agent token"        //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errInvalidDiscoveryToken         = "Operation not authorized: invalid registration token" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errNodeMissingFromContext        = "Node object missing from context"
	errNoActiveConfig                = "no active configuration version"
	errEdgeResourceOutsideRelease    = "resource is outside the node release"
	errPagesPackageVersionMismatch   = "pagesPackageVersionMismatch"
	errPagesPackageRangeInvalid      = "pagesPackageRangeInvalid"
	errPagesPackageRangeUnsupported  = "pagesPackageRangeUnsupported"
	errPagesDeliveryUnavailable      = "pagesDeliveryUnavailable"
	errPingoraNodeRequired           = "node engine must be OpenFlare Edge"
	errNodeNotFound                  = "node was not found"
	errComputeNodeRequired           = "computeNodeRequired"
	errNodeIDRequired                = "node_id must not be empty"
	errVersionRequired               = "version must not be empty"
	errInvalidApplyResult            = "result must be success, warning or failed"
	errIPRequired                    = "ip must not be empty"
	errIPInvalid                     = "invalid IP address format"
	errAgentVersionRequired          = "version must not be empty"
	errNodeIDConflict                = "node identifier conflict; please try again"
	errRegistrationKeyInvalid        = "invalid discovery registration key"
	errRegistrationCredentialChanged = "discovery enrollment credential has changed; use the assigned agent token"
	errNodeEngineChanged             = "node engine differs from the reporting agent; register with the active agent"
	errPingoraReleaseRequired        = "publish an OpenFlare Edge configuration before migrating the node"
	errPingoraContractUnsupported    = "unsupported OpenFlare Edge configuration contract; upgrade the Edge binary"
	errNodeQuarantined               = "node is quarantined and access has been revoked"
	errTLSKeysRequestInvalid         = "invalid TLS key fetch request"
	errAgentOperationFailed          = "agent operation failed"
)

// agentError carries an explicit HTTP status for handler mapping.
type agentError struct {
	status int
	msg    string
}

func (e *agentError) Error() string { return e.msg }

func newAgentError(status int, msg string) error {
	return &agentError{status: status, msg: msg}
}

func newAgentValidationError(msg string) error {
	return newAgentError(http.StatusBadRequest, msg)
}

func newAgentConflictError(msg string) error {
	return newAgentError(http.StatusConflict, msg)
}

// IsAgentValidationError reports whether err is a client-correctable payload error.
func IsAgentValidationError(err error) bool {
	var ae *agentError
	return errors.As(err, &ae) && ae.status == http.StatusBadRequest
}
