// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package listener

import (
	"context"
	"time"
)

// NodeStatusRef identifies the node whose lifecycle status changed without coupling listener to persistence models.
type NodeStatusRef struct {
	RecordID    uint
	NodeID      string
	Name        string
	NodeType    string
	Quarantined bool
}

// NodeRegistered is emitted after a new edge node record is persisted.
type NodeRegistered struct {
	NodeID string
}

// NodeDeleted is emitted after an edge node record is removed.
type NodeDeleted struct {
	NodeID string
}

// NodeStatusChange describes a committed connection or runtime health transition.
type NodeStatusChange struct {
	RecordID       uint
	NodeID         string
	NodeName       string
	NodeType       string
	PreviousStatus string
	Status         string
	OccurredAt     time.Time
}

// NodeRegisteredHandler handles node registration lifecycle events.
type NodeRegisteredHandler func(ctx context.Context, event NodeRegistered)

// NodeDeletedHandler handles node deletion lifecycle events.
type NodeDeletedHandler func(ctx context.Context, event NodeDeleted)

var (
	nodeRegisteredDispatcher        eventDispatcher[NodeRegistered]
	nodeDeletedDispatcher           eventDispatcher[NodeDeleted]
	nodeConnectionChangedDispatcher eventDispatcher[NodeStatusChange]
	nodeHealthChangedDispatcher     eventDispatcher[NodeStatusChange]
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

// OnNodeConnectionChanged subscribes to node connectivity transitions.
func OnNodeConnectionChanged(handler func(context.Context, NodeStatusChange)) {
	nodeConnectionChangedDispatcher.subscribe(handler)
}

// EmitNodeConnectionChanged dispatches a connection transition for a managed node.
func EmitNodeConnectionChanged(ctx context.Context, node NodeStatusRef, previous, status string, occurredAt time.Time) {
	if !node.Quarantined {
		emitNodeStatusChange(ctx, &nodeConnectionChangedDispatcher, node, previous, status, occurredAt)
	}
}

// OnNodeHealthChanged subscribes to reported runtime health transitions.
func OnNodeHealthChanged(handler func(context.Context, NodeStatusChange)) {
	nodeHealthChangedDispatcher.subscribe(handler)
}

// EmitNodeHealthChanged dispatches a reported runtime health transition.
func EmitNodeHealthChanged(ctx context.Context, node NodeStatusRef, previous, status string, occurredAt time.Time) {
	emitNodeStatusChange(ctx, &nodeHealthChangedDispatcher, node, previous, status, occurredAt)
}

func emitNodeStatusChange(ctx context.Context, dispatcher *eventDispatcher[NodeStatusChange], node NodeStatusRef, previous, status string, occurredAt time.Time) {
	if node.NodeID == "" || previous == status {
		return
	}
	dispatcher.emit(ctx, NodeStatusChange{
		RecordID:       node.RecordID,
		NodeID:         node.NodeID,
		NodeName:       node.Name,
		NodeType:       node.NodeType,
		PreviousStatus: previous,
		Status:         status,
		OccurredAt:     occurredAt,
	})
}
