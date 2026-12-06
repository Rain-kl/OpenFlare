// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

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

// DNSInstanceDisconnected requests that transports close any connection for the instance.
type DNSInstanceDisconnected struct {
	InstanceID string
	Reason     string
}

var dnsInstanceDisconnectedDispatcher eventDispatcher[DNSInstanceDisconnected]

// OnDNSInstanceDisconnected registers a DNS connection invalidation handler.
func OnDNSInstanceDisconnected(handler func(context.Context, DNSInstanceDisconnected)) {
	dnsInstanceDisconnectedDispatcher.subscribe(handler)
}

// EmitDNSInstanceDisconnected publishes a DNS instance change that invalidates the connection.
func EmitDNSInstanceDisconnected(ctx context.Context, event DNSInstanceDisconnected) {
	dnsInstanceDisconnectedDispatcher.emit(ctx, event)
}

// DNSSnapshotPublished announces that a replacement DNS snapshot is ready to pull.
type DNSSnapshotPublished struct{}

var dnsSnapshotPublishedDispatcher eventDispatcher[DNSSnapshotPublished]

// OnDNSSnapshotPublished subscribes to DNS snapshot publication.
func OnDNSSnapshotPublished(handler func(context.Context, DNSSnapshotPublished)) {
	dnsSnapshotPublishedDispatcher.subscribe(handler)
}

// EmitDNSSnapshotPublished notifies subscribers that a new DNS snapshot is ready.
func EmitDNSSnapshotPublished(ctx context.Context, event DNSSnapshotPublished) {
	dnsSnapshotPublishedDispatcher.emit(ctx, event)
}
