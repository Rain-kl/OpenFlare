// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package nettools implements admin diagnostic operations and HTTP handlers for
// multi-location Ping/TCPing, Traceroute, ASN/IP intelligence lookup, DNS/ECS queries,
// network quality matrix inspection, and dataset synchronization.
package nettools

import "net/http"

const (
	errTargetRequired         = "target is required"
	errTargetInvalid          = "invalid target hostname or IP address"
	errTargetPrivateBlocked   = "private, loopback, link-local, or internal targets are not permitted"
	errResolverInvalid        = "invalid DNS resolver host or port"
	errResolverPrivate        = "private or internal DNS resolvers are not permitted"
	errECSSubnetInvalid       = "invalid EDNS0 client subnet CIDR prefix"
	errDNSRecordTypeInvalid   = "unsupported DNS record type"
	errPingProtocolInvalid    = "ping protocol must be icmp, tcp, or http"
	errTraceProtocolInvalid   = "traceroute protocol must be icmp, udp, or tcp"
	errDomainRequired         = "domain is required"
	errInvalidASN             = "valid non-zero ASN is required"
	errNoEligibleNodes        = "no eligible online edge nodes available for probe dispatch"
	errTaskNotFound           = "network probe task was not found or has expired"
	errInvalidPort            = "port must be between 1 and 65535"
	errLookupInputRequired    = "query IP, hostname, or ASN is required"
	errASPathTargetRequired   = "target_asn or target_ip is required"
	errPredictTargetRequired  = "target_ip, target_asn, or target_country is required"
	errHostnameNoPublicIP     = "hostname did not resolve to any valid public IP address"
	errProbeTargetNotFound    = "probe target was not found"
	errProbeTargetDuplicate   = "probe target with same ip, protocol, and port already exists"
	errProbeTargetProto       = "probe_proto must be icmp, tcp, or traceroute"
	errProbeTargetType        = "target_type must be public_anchor, customer_isp, or manual"
	errProbeTargetAnycast     = "anycast_status must be unknown, unicast, or confirmed"
	errProbeTargetIPInvalid   = "probe target must be a valid public IPv4 or IPv6 address"
	errDNSQueryFailed         = "DNS query failed"
	errNetToolsOperation      = "network tools operation failed"
	errNetworkQualityDisabled = "network quality analysis is disabled"
)

// validationError marks user-correctable input problems so the HTTP boundary can
// answer 400 without exposing internal errors.
type validationError struct {
	msg string
}

func (e *validationError) Error() string { return e.msg }

// StatusCode returns HTTP 400 for input validation errors.
func (e *validationError) StatusCode() int { return http.StatusBadRequest }

func newValidationError(msg string) error { return &validationError{msg: msg} }

// notFoundError marks a missing resource or an expired diagnostic task.
type notFoundError struct {
	msg string
}

func (e *notFoundError) Error() string { return e.msg }

// StatusCode returns HTTP 404 for missing network-tools resources.
func (e *notFoundError) StatusCode() int { return http.StatusNotFound }

func newNotFoundError(msg string) error { return &notFoundError{msg: msg} }
