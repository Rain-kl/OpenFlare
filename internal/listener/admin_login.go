// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package listener provides domain event dispatch for cross-module integration.
// Core domains emit events here; operational modules (push, webhooks, etc.)
// subscribe at the application composition root.
package listener

import "context"

// AdminUserRef identifies an administrator account on domain login events without coupling listener to ORM models.
type AdminUserRef struct {
	ID       uint64 `json:"id,string"`
	Username string `json:"username"`
	Nickname string `json:"nickname"`
	Email    string `json:"email"`
	IsAdmin  bool   `json:"is_admin"`
}

// AdminLoggedIn is emitted when an administrator successfully authenticates.
type AdminLoggedIn struct {
	User *AdminUserRef
	IP   string
}

// AdminLoggedInHandler handles administrator login domain events.
type AdminLoggedInHandler func(ctx context.Context, event AdminLoggedIn)

var adminLoggedInDispatcher eventDispatcher[AdminLoggedIn]

// OnAdminLoggedIn registers a handler for administrator login events.
// Handlers must be registered during application bootstrap before serving traffic.
func OnAdminLoggedIn(handler AdminLoggedInHandler) {
	adminLoggedInDispatcher.subscribe(handler)
}

// EmitAdminLoggedIn dispatches an administrator login event to all registered handlers.
func EmitAdminLoggedIn(ctx context.Context, user *AdminUserRef, ip string) {
	if user == nil || !user.IsAdmin {
		return
	}
	adminLoggedInDispatcher.emit(ctx, AdminLoggedIn{User: user, IP: ip})
}
