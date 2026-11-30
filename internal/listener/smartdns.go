// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package listener

import "context"

// SmartDNSSnapshotDirty is emitted when routing configuration, policies, tags, or domain bindings change.
type SmartDNSSnapshotDirty struct {
	Reason string
}

// SmartDNSSnapshotDirtyHandler handles snapshot invalidation notifications.
type SmartDNSSnapshotDirtyHandler func(ctx context.Context, event SmartDNSSnapshotDirty)

var smartDNSSnapshotDirtyDispatcher eventDispatcher[SmartDNSSnapshotDirty]

// OnSmartDNSSnapshotDirty registers a listener for SmartDNS snapshot invalidation events.
func OnSmartDNSSnapshotDirty(handler SmartDNSSnapshotDirtyHandler) {
	smartDNSSnapshotDirtyDispatcher.subscribe(handler)
}

// EmitSmartDNSSnapshotDirty dispatches a SmartDNS snapshot dirty event to all registered listeners.
func EmitSmartDNSSnapshotDirty(ctx context.Context, event SmartDNSSnapshotDirty) {
	smartDNSSnapshotDirtyDispatcher.emit(ctx, event)
}
