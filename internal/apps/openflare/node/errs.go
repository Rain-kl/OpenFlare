// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package node defines node validation and management error messages.
package node

import (
	"errors"
	"net/http"
)

const (
	errInvalidNodeListQuery      = "invalid node list parameters"
	errListNodesFailed           = "Failed to load nodes"
	errNodeNameRequired          = "node name must not be empty"
	errNodeIPTooLong             = "Node IP must not exceed 64 characters"
	errNodeIPInvalid             = "Invalid node IP address format"
	errOFCPeerListenPort         = "invalidOFCPeerListenPort"
	errTunnelIngressPortConflict = "tunnelServicePortInUse"
	errComputeConnectionMode     = "invalidComputeConnectionMode"
	errComputeRelayPoolRequired  = "computeRelayPoolRequired"
	errComputeRelayPoolInvalid   = "computeRelayPoolNotFound"
	errComputeDirectURL          = "invalidComputeDirectURL"
	errNodeIPManualRequired      = "A node IP is required when IP locking is enabled"
	errNodeGeoNameTooLong        = "Node location name must not exceed 128 characters"
	errNodeGeoCoordinateMismatch = "Both latitude and longitude are required"
	errNodeGeoLatitudeInvalid    = "Latitude must be between -90 and 90"
	errNodeGeoLongitudeInvalid   = "Longitude must be between -180 and 180"
	errNodeIDConflict            = "node identifier conflict; please try again"
	errNodeNotFound              = "node was not found"
	errNodeForceSyncFailed       = "node is offline or the synchronization command could not be sent over WebSocket"
	errNoActiveConfigVersion     = "no active configuration version"
	errAgentPreviewTagInvalid    = "the selected version is not a preview release"
	errAgentStableTagInvalid     = "a preview release cannot be selected for a stable update"
	errEdgeUpdateUnsupported     = "this Edge installation does not support managed updates"
	errEdgeUpdateUnavailable     = "no newer Edge release is available in the selected channel"
	errEdgeReleaseLookup         = "could not check Edge releases"
	errNodeQuarantined           = "node is quarantined"
	errRuntimeLogsUnavailable    = "node runtime log stream is unavailable"
	errNodeOperationFailed       = "node operation failed"
)

// logicError carries an explicit HTTP status so handlers never infer semantics
// from message text and internal failures stay sanitized.
type logicError struct {
	status int
	msg    string
}

func (e *logicError) Error() string { return e.msg }

func newValidationError(msg string) error {
	return &logicError{status: http.StatusBadRequest, msg: msg}
}

func newConflictError(msg string) error {
	return &logicError{status: http.StatusConflict, msg: msg}
}

// IsValidationError reports whether err is a client-correctable input error.
func IsValidationError(err error) bool {
	var le *logicError
	return errors.As(err, &le) && le.status == http.StatusBadRequest
}
