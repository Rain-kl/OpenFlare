// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store persists accounts, OAuth sources and personal access tokens.
package store

const (
	errAuthSourceNameRequired               = "authentication source name must not be empty"
	errAuthSourceNameInvalid                = "authentication source name may only contain letters, digits, hyphens and underscores, and must start with a letter or digit"
	errAuthSourceTypeUnsupported            = "authentication source type must be oidc"
	errAuthSourceDiscoveryURLRequired       = "OIDC authentication sources require a Discovery URL"
	errAuthSourceClientCredentialsRequired  = "client ID and Client Secret are required before enabling an authentication source" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errAuthSourceIDRequired                 = "authentication source ID must not be empty"
	errExternalAccountBindingIncomplete     = "external account binding information is incomplete"
	errExternalAccountAlreadyBoundToAnother = "this external account is bound to another user"
	errUserIDRequired                       = "user ID must not be empty"
	errExternalAccountBindingIDRequired     = "account binding ID must not be empty"
	configTypeSystem                        = "system"
)
