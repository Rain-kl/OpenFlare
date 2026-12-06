// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tunnel

import "net/http"

const (
	errTunnelTransportUnsupported = "Edge tunnel ingress requires Noise"
	errTunnelReleaseNotFound      = "no stable tunnel release available"
	errTunnelUpdateTagRequired    = "update_tag cannot be empty"
	errTunnelNotFound             = "tunnel not found"
	errTunnelNameRequired         = "name is required"
	errTunnelRegionInvalid        = "tunnelRegionInvalid"
	errTunnelEdgeAddressInvalid   = "tunnelEdgeAddressInvalid"
	errTunnelEdgeNotListening     = "tunnelEdgeNotListening"
	errTunnelServicePortInUse     = "tunnelServicePortInUse"
	errTunnelDisabled             = "tunnel is disabled"
	errTunnelTokenInvalid         = "invalid tunnel access token"
	errTunnelQuarantined          = "tunnel is quarantined"
	errTunnelInUseByProxyRoutes   = "tunnel is bound by active proxy routes"
	errTunnelHACountInvalid       = "ha_relay_count must be between 1 and 10"
	errTunnelCIDRInvalid          = "invalid CIDR expression in target CIDR list"
	errTunnelMaxConnectorsInvalid = "max_connectors must be non-negative"
	errTunnelConnectorRequired    = "connector_id is required"
	errTunnelConnectorNotFound    = "tunnel connector not found"
	errTunnelConnectorRevoked     = "tunnel connector has been revoked"
	errTunnelConnectorLimitHit    = "maximum concurrent connector replicas reached for this tunnel"
	errTunnelDesiredRelaysInvalid = "desired relay list is empty or contains invalid entries"
	errTunnelEdgeUnavailable      = "requested Edge is unavailable or outside the tunnel region"
	errTunnelServiceNotFound      = "tunnel service not found"
	errTunnelServiceNameRequired  = "service name is required"
	errTunnelServiceTypeInvalid   = "service_type must be tcp or udp"
	errTunnelServiceAddrInvalid   = "target_addr must be host:port"
	errTunnelServicePortConflict  = "listen_port must be between 1 and 65535"
	errInvalidUpdateChannel       = "update channel must be stable or preview"
	errInvalidJSONPayload         = "invalid JSON field"
	errTunnelOperationFailed      = "tunnel operation failed"
)

// logicError carries an explicit HTTP status for handler mapping.
type logicError struct {
	status int
	msg    string
}

func (e *logicError) Error() string { return e.msg }

// StatusCode returns the HTTP status code associated with this error.
func (e *logicError) StatusCode() int { return e.status }

func newValidationError(msg string) error {
	return &logicError{status: http.StatusBadRequest, msg: msg}
}

func newNotFoundError(msg string) error {
	return &logicError{status: http.StatusNotFound, msg: msg}
}

func newConflictError(msg string) error {
	return &logicError{status: http.StatusConflict, msg: msg}
}

// quarantineError marks a quarantined relay, tunnel, or connector.
type quarantineError struct {
	msg string
}

func (e *quarantineError) Error() string { return e.msg }

func newQuarantineError(msg string) error {
	return &quarantineError{msg: msg}
}
