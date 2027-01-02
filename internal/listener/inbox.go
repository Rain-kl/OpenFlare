// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package listener

import (
	"context"
	"time"
)

// InboxMessageCreated is emitted after a new inbox message is persisted for the first time.
type InboxMessageCreated struct {
	MessageID uint64
	Source    string
	EventID   string
	Priority  string
	Title     string
	Content   string
	Link      string
	LinkText  string
	CreatedAt time.Time
}

var inboxMessageCreatedDispatcher eventDispatcher[InboxMessageCreated]

// OnInboxMessageCreated subscribes to newly created inbox messages.
func OnInboxMessageCreated(handler func(context.Context, InboxMessageCreated)) {
	inboxMessageCreatedDispatcher.subscribe(handler)
}

// EmitInboxMessageCreated dispatches a newly created inbox message to registered subscribers.
func EmitInboxMessageCreated(ctx context.Context, event InboxMessageCreated) {
	if event.MessageID == 0 || event.Source == "" || event.EventID == "" {
		return
	}
	inboxMessageCreatedDispatcher.emit(ctx, event)
}
