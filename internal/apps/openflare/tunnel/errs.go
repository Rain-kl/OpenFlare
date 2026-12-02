// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import "net/http"

const (
	errPoolNotFound                    = "tunnel relay pool not found"
	errPoolKeyRequired                 = "pool_key is required"
	errPoolKeyInvalid                  = "pool_key must contain only lowercase letters, digits, hyphens, or underscores"
	errPoolNameRequired                = "name is required"
	errPoolKeyExists                   = "pool_key already exists"
	errPoolDefaultCannotDelete         = "default relay pool cannot be deleted"
	errPoolHasComputeInstances         = "relay pool still contains Compute instances"
	errPoolHasRelaysOrTunnels          = "relay pool still contains relays or tunnels"
	errPoolPolicyInvalid               = "routing_policy_json must be valid JSON"
	errRelayNotFound                   = "tunnel relay not found"
	errRelayNameRequired               = "name is required"
	errRelayPublicAddrRequired         = "public_addr is required"
	errRelayPortInvalid                = "port must be between 1 and 65535"
	errRelayOptionalPortInvalid        = "port must be between 0 and 65535"
	errRelayTransportsInvalid          = "supported_transports must contain valid transports (noise, websocket, tls, tcp)"
	errRelayTokenInvalid               = "invalid relay access token"
	errRelayDiscoveryTokenInvalid      = "invalid relay discovery token"
	errRelayQuarantined                = "tunnel relay is quarantined"
	errRelayReleaseNotFound            = "no stable tunnel release available"
	errRelayUpdateTagRequired          = "update_tag cannot be empty"
	errTunnelNotFound                  = "tunnel not found"
	errTunnelNameRequired              = "name is required"
	errTunnelRegionInvalid             = "tunnelRegionInvalid"
	errTunnelRegionL4MigrationRequired = "tunnelRegionL4MigrationRequired"
	errTunnelDisabled                  = "tunnel is disabled"
	errTunnelTokenInvalid              = "invalid tunnel access token"
	errTunnelQuarantined               = "tunnel is quarantined"
	errTunnelInUseByProxyRoutes        = "tunnel is bound by active proxy routes"
	errTunnelHACountInvalid            = "ha_relay_count must be between 1 and 10"
	errTunnelTransportInvalid          = "preferred_transport must be one of auto, noise, websocket, tls, tcp"
	errTunnelCIDRInvalid               = "invalid CIDR expression in target CIDR list"
	errTunnelMaxConnectorsInvalid      = "max_connectors must be non-negative"
	errTunnelConnectorRequired         = "connector_id is required"
	errTunnelConnectorNotFound         = "tunnel connector not found"
	errTunnelConnectorRevoked          = "tunnel connector has been revoked"
	errTunnelConnectorLimitHit         = "maximum concurrent connector replicas reached for this tunnel"
	errTunnelDesiredRelaysInvalid      = "desired relay list is empty or contains invalid entries"
	errTunnelRelayNotInPool            = "requested relay is unavailable or outside the tunnel pool"
	errTunnelServiceNotFound           = "tunnel service not found"
	errTunnelServiceNameRequired       = "service name is required"
	errTunnelServiceTypeInvalid        = "service_type must be tcp or udp"
	errTunnelServiceAddrInvalid        = "target_addr must be host:port"
	errTunnelServicePortConflict       = "listen_port must be between 1 and 65535"
	errInvalidUpdateChannel            = "update channel must be stable or preview"
	errInvalidJSONPayload              = "invalid JSON field"
	errTunnelOperationFailed           = "tunnel operation failed"
)

// logicError carries an explicit HTTP status for handler mapping.
type logicError struct {
	status int
	msg    string
}

func (e *logicError) Error() string { return e.msg }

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
