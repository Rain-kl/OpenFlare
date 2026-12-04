// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package repository holds legacy data-access helpers being retired into domain controlplane modules.
package repository

const (
	errDatabaseNotInitialized               = "database not initialized"
	errAuthSourceNameRequired               = "authentication source name must not be empty"
	errAuthSourceIDRequired                 = "authentication source ID must not be empty"
	errExternalAccountBindingIncomplete     = "external account binding information is incomplete"
	errExternalAccountAlreadyBoundToAnother = "this external account is bound to another user"
	errUserIDRequired                       = "user ID must not be empty"
	errExternalAccountBindingIDRequired     = "account binding ID must not be empty"
	configTypeSystem                        = "system"
)

const (
	colName           = "name"
	colEnabled        = "enabled"
	colType           = "type"
	colClients        = "clients"
	colTunnelID       = "tunnel_id"
	colState          = "state"
	colLeaseExpiresAt = "lease_expires_at"
)
