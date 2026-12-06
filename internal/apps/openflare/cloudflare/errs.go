// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cloudflare

import "net/http"

const (
	errDNSProviderScopeUnavailable = "no DNS account covers this domain"
	errConnectionNotConfigured     = "no Cloudflare connection is configured"
	errConnectionSourceInvalid     = "invalid Cloudflare connection source"
	errStandaloneInputRequired     = "enter a Cloudflare API token"
	errStandaloneInputInvalid      = "configured Cloudflare API token is invalid"
	errDNSAccountInvalid           = "select a valid Cloudflare DNS account"
	errGroupNameRequired           = "group name must not be empty"
	errGroupNodeSame               = "primary and standby nodes must be different"
	errGroupTargetModeInvalid      = "select a valid target mode"
	errRecordTypeInvalid           = "select a CNAME, A or AAAA record type"
	errRecordContentInvalid        = "invalid DNS record value; check the domain name or IP address"
	errGroupTTLInvalid             = "TTL must be 1 (automatic) or an integer between 60 and 86400 seconds"
	errNodeInvalid                 = "select a valid edge node"
	errNodeQuarantined             = "the selected edge node is quarantined"
	errNodeIPv4Required            = "the active node requires a valid IPv4 address"
	errGroupDisabled               = "target group is disabled"
	errMemberExists                = "this domain already belongs to another target group"
	errMultipleDNSRecords          = "multiple Cloudflare DNS records have the same name; remove the duplicates manually first"
	errSyncFailed                  = "Cloudflare DNS synchronization failed"
	errDeleteRemoteFailed          = "failed to delete Cloudflare DNS record"
	errTaskDispatchFailed          = "unable to enqueue Cloudflare synchronization task"
	errOperationFailed             = "Cloudflare operation failed"
	errTargetGroupSame             = "target group must differ from the current group"
	errTargetGroupInvalid          = "target group was not found"
	errNoMembersSelected           = "no members selected"
	errSmartDNSDelegationUnset     = "configure the SmartDNS delegation domain in system settings first"
	errSmartDNSPolicyInvalid       = "select a valid SmartDNS routing policy"
	errSmartDNSHostInvalid         = "SmartDNS CNAME target host must be a valid subdomain of the delegation domain"
	errSmartDNSProxyUnsupported    = "SmartDNS pointing groups cannot enable Cloudflare proxy"
)

type validationError struct {
	msg string
}

func (e *validationError) Error() string { return e.msg }

// StatusCode returns HTTP 400 for Cloudflare validation failures.
func (e *validationError) StatusCode() int { return http.StatusBadRequest }

func newValidationError(msg string) error {
	return &validationError{msg: msg}
}

type conflictError struct {
	msg string
}

func (e *conflictError) Error() string { return e.msg }

// StatusCode returns HTTP 409 for Cloudflare state conflicts.
func (e *conflictError) StatusCode() int { return http.StatusConflict }

type dispatchError struct {
	err error
}

func (e *dispatchError) Error() string { return errTaskDispatchFailed }
func (e *dispatchError) Unwrap() error { return e.err }
