// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

const (
	errInstanceNotFound       = "DNS instance not found"
	errInstanceEmbeddedLocked = "embedded SmartDNS instance cannot be deleted or downgraded"
	errInstanceNameRequired   = "DNS instance name is required and must not exceed 128 characters"
	// InstanceQuarantinedMessage describes an isolated DNS instance.
	InstanceQuarantinedMessage = "DNS instance is quarantined"
	errInstanceIDExists        = "instance_id is already registered; rotate or reuse its access token instead"
	// InstanceTokenInvalidMessage describes an unauthenticated request.
	InstanceTokenInvalidMessage = "invalid DNS instance authentication token" //nolint:gosec // user-facing error message, not a credential

	// PolicyNotFoundMessage is returned when a requested policy is absent.
	PolicyNotFoundMessage  = "DNS routing policy not found"
	errPolicyNameRequired  = "policy name is required and must not exceed 128 characters"
	errPolicyDefaultLocked = "default DNS policy cannot be deleted"
	errPolicyInUse         = "policy is referenced by Cloudflare SmartDNS pointing groups; unlink it first"
	// PolicyGraphInvalidMessage is the validation message for an unsupported decision graph.
	PolicyGraphInvalidMessage  = "invalid policy decision graph or JDM configuration"
	errPolicyStrategyInvalid   = "unsupported scheduling strategy type"
	errPolicyFallbackInvalid   = "unsupported fallback strategy type"
	errPolicyScopeInvalid      = "unsupported policy scope type"
	errPolicyScopeDomainEmpty  = "at least one domain pattern is required for domain-scoped policies"
	errPolicyTTLInvalid        = "policy TTL must be between 10 and 86400 seconds"
	errPolicyMaxAnswersInvalid = "policy max_answers must be between 1 and 16"
)

type domainError struct {
	status  int
	message string
}

func (e *domainError) Error() string { return e.message }

func (e *domainError) StatusCode() int { return e.status }

func newDomainError(status int, message string) error {
	return &domainError{status: status, message: message}
}
