// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package listener

import "context"

// NetworkQualityToggled is emitted when the global network quality and NetIntel switch changes.
type NetworkQualityToggled struct {
	Enabled bool
}

// NetworkQualityToggledHandler handles network quality enable/disable events.
type NetworkQualityToggledHandler func(ctx context.Context, event NetworkQualityToggled)

var networkQualityToggledDispatcher eventDispatcher[NetworkQualityToggled]

// OnNetworkQualityToggled registers a listener for network quality toggle events.
func OnNetworkQualityToggled(handler NetworkQualityToggledHandler) {
	networkQualityToggledDispatcher.subscribe(handler)
}

// EmitNetworkQualityToggled dispatches a network quality toggle event to all registered listeners.
func EmitNetworkQualityToggled(ctx context.Context, event NetworkQualityToggled) {
	networkQualityToggledDispatcher.emit(ctx, event)
}
