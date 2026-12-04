// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package listener

import "context"

// TunnelConfigurationChanged describes a tunnel configuration revision ready to pull.
type TunnelConfigurationChanged struct {
	TunnelID           uint
	EdgeIngressChanged bool
}

var tunnelConfigurationChangedDispatcher eventDispatcher[TunnelConfigurationChanged]

// OnTunnelConfigurationChanged registers a tunnel configuration subscriber.
func OnTunnelConfigurationChanged(handler func(context.Context, TunnelConfigurationChanged)) {
	tunnelConfigurationChangedDispatcher.subscribe(handler)
}

// EmitTunnelConfigurationChanged notifies subscribers after the revision is persisted.
func EmitTunnelConfigurationChanged(ctx context.Context, event TunnelConfigurationChanged) {
	tunnelConfigurationChangedDispatcher.emit(ctx, event)
}
