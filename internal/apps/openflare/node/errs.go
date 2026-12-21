// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package node defines node validation and management error messages.
package node

import (
	"errors"
	"net/http"
)

const (
	errInvalidNodeListQuery          = "invalid node list parameters"
	errInvalidNodeObservabilityQuery = "invalidNodeObservabilityQuery"
	errListNodesFailed               = "Failed to load nodes"
	errNodeNameRequired              = "node name must not be empty"
	errNodeIPTooLong                 = "Node IP must not exceed 64 characters"
	errNodeIPInvalid                 = "Invalid node IP address format"
	errOFCPeerListenPort             = "invalidOFCPeerListenPort"
	errTunnelIngressPortConflict     = "tunnelServicePortInUse"
	errNodeIPManualRequired          = "A node IP is required when IP locking is enabled"
	errNodeGeoNameTooLong            = "Node location name must not exceed 128 characters"
	errNodeGeoCoordinateMismatch     = "Both latitude and longitude are required"
	errNodeGeoLatitudeInvalid        = "Latitude must be between -90 and 90"
	errNodeGeoLongitudeInvalid       = "Longitude must be between -180 and 180"
	errNodeIDConflict                = "node identifier conflict; please try again"
	errNodeNotFound                  = "node was not found"
	errNodeForceSyncFailed           = "node is offline or the synchronization command could not be sent over WebSocket"
	errNoActiveConfigVersion         = "no active configuration version"
	errEdgeEngineRequired            = "node engine must be OpenFlare Edge"
	errEdgeUpdateUnsupported         = "this Edge installation does not support managed updates"
	errEdgeUpdateUnavailable         = "no newer Edge release is available in the selected channel"
	errEdgeReleaseLookup             = "could not check Edge releases"
	errNodeQuarantined               = "node is quarantined"
	errRuntimeLogsUnavailable        = "node runtime log stream is unavailable"
	errNodeOperationFailed           = "node operation failed"
)

// logicError carries an explicit HTTP status so handlers never infer semantics
// from message text and internal failures stay sanitized.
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

func newConflictError(msg string) error {
	return &logicError{status: http.StatusConflict, msg: msg}
}

// IsValidationError reports whether err is a client-correctable input error.
func IsValidationError(err error) bool {
	var le *logicError
	return errors.As(err, &le) && le.status == http.StatusBadRequest
}
