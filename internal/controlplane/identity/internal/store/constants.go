// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package store persists accounts, OAuth sources and personal access tokens.
package store

const (
	errAuthSourceNameRequired               = "authentication source name must not be empty"
	errAuthSourceIDRequired                 = "authentication source ID must not be empty"
	errExternalAccountBindingIncomplete     = "external account binding information is incomplete"
	errExternalAccountAlreadyBoundToAnother = "this external account is bound to another user"
	errUserIDRequired                       = "user ID must not be empty"
	errExternalAccountBindingIDRequired     = "account binding ID must not be empty"
	configTypeSystem                        = "system"
)
