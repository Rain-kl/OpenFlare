// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package listener

import "context"

// UserDeleted signals that a user account and its core identity rows were removed.
type UserDeleted struct {
	UserID uint64
}

var userDeletedDispatcher eventDispatcher[UserDeleted]

// OnUserDeleted registers a subscriber notified when a user account is deleted.
func OnUserDeleted(handler func(context.Context, UserDeleted)) {
	userDeletedDispatcher.subscribe(handler)
}

// EmitUserDeleted notifies subscribers that a user account was deleted.
func EmitUserDeleted(ctx context.Context, event UserDeleted) {
	userDeletedDispatcher.emit(ctx, event)
}
