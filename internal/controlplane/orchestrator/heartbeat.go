// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package orchestrator

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// PersistHeartbeatFacts records the node profile and reported health changes atomically.
func PersistHeartbeatFacts(ctx context.Context, nodeID string, profile *protocol.NodeSystemProfile, events []protocol.NodeHealthEvent, reportedAt time.Time) error {
	if profile == nil && events == nil {
		return nil
	}
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if err := node.SaveSystemProfile(txCtx, nodeID, profile, reportedAt); err != nil {
			return err
		}
		return observability.ReconcileHealthEvents(txCtx, nodeID, events, reportedAt)
	})
}
