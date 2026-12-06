// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package tunnel owns Tunnel configuration revisions and Edge routing topology.
package tunnel

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// SiteBindingsChanged refreshes previous and current connector configurations after a site change.
func SiteBindingsChanged(ctx context.Context, previousID, currentID uint) {
	refreshConfiguration(ctx, previousID, false)
	if currentID != previousID {
		refreshConfiguration(ctx, currentID, false)
	}
}

// ServiceConfigurationChanged refreshes connectors and Edge ingress after an L4 service change.
func ServiceConfigurationChanged(ctx context.Context, tunnelID uint) {
	refreshConfiguration(ctx, tunnelID, true)
}

func refreshConfiguration(ctx context.Context, tunnelID uint, edgeIngressChanged bool) {
	if tunnelID == 0 {
		return
	}
	if err := store.IncrementConfigRevision(ctx, tunnelID); err != nil {
		logger.WarnF(ctx, "[Tunnel] increment configuration revision for tunnel %d: %v", tunnelID, err)
		return
	}
	listener.EmitTunnelConfigurationChanged(ctx, listener.TunnelConfigurationChanged{
		TunnelID: tunnelID, EdgeIngressChanged: edgeIngressChanged,
	})
}
