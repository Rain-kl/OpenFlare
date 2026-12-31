// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package listener

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// EdgeCachePurgeRequested signals that an operator requested active edge cache eviction.
type EdgeCachePurgeRequested struct {
	Command protocol.CachePurgeCommand
}

var edgeCachePurgeDispatcher eventDispatcher[EdgeCachePurgeRequested]

// OnEdgeCachePurgeRequested registers a subscriber that broadcasts cache purge commands to edge nodes.
func OnEdgeCachePurgeRequested(handler func(context.Context, EdgeCachePurgeRequested)) {
	edgeCachePurgeDispatcher.subscribe(handler)
}

// EmitEdgeCachePurgeRequested notifies registered transports to purge edge cache entries.
func EmitEdgeCachePurgeRequested(ctx context.Context, event EdgeCachePurgeRequested) {
	edgeCachePurgeDispatcher.emit(ctx, event)
}
