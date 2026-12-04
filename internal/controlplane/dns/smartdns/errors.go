// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package smartdns

const (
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

type policyError struct {
	status  int
	message string
}

func (e *policyError) Error() string { return e.message }

func (e *policyError) StatusCode() int { return e.status }

func newPolicyError(status int, message string) error {
	return &policyError{status: status, message: message}
}
