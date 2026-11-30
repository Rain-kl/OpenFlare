// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package listener

import "context"

// NodeRegistered is emitted after a new edge node record is persisted.
type NodeRegistered struct {
	NodeID string
}

// NodeDeleted is emitted after an edge node record is removed.
type NodeDeleted struct {
	NodeID string
}

// NodeRegisteredHandler handles node registration lifecycle events.
type NodeRegisteredHandler func(ctx context.Context, event NodeRegistered)

// NodeDeletedHandler handles node deletion lifecycle events.
type NodeDeletedHandler func(ctx context.Context, event NodeDeleted)

var (
	nodeRegisteredDispatcher eventDispatcher[NodeRegistered]
	nodeDeletedDispatcher    eventDispatcher[NodeDeleted]
)

// OnNodeRegistered registers a handler for node registration events.
func OnNodeRegistered(handler NodeRegisteredHandler) {
	nodeRegisteredDispatcher.subscribe(handler)
}

// EmitNodeRegistered dispatches a node registration event to all registered handlers.
func EmitNodeRegistered(ctx context.Context, nodeID string) {
	if nodeID == "" {
		return
	}
	nodeRegisteredDispatcher.emit(ctx, NodeRegistered{NodeID: nodeID})
}

// OnNodeDeleted registers a handler for node deletion events.
func OnNodeDeleted(handler NodeDeletedHandler) {
	nodeDeletedDispatcher.subscribe(handler)
}

// EmitNodeDeleted dispatches a node deletion event to all registered handlers.
func EmitNodeDeleted(ctx context.Context, nodeID string) {
	if nodeID == "" {
		return
	}
	nodeDeletedDispatcher.emit(ctx, NodeDeleted{NodeID: nodeID})
}
