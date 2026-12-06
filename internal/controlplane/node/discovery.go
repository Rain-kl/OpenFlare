// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// DiscoveredEdge contains the identity and normalized facts supplied by the enrollment flow.
type DiscoveredEdge struct {
	OwnerUserID uint64
	NodeID      string
	AccessToken string
	Runtime     RuntimeState
	Retryable   bool
}

// IngressCheck checks the default TCP ingress port against existing service reservations.
type IngressCheck func(ctx context.Context, ownerID uint64, nodeID string, id uint, port uint16) (bool, error)

// RegisterDiscoveredEdge inserts a new Edge and its default ingress assignment in one transaction.
// A repeat enrollment using a retry key leaves all previously persisted facts intact.
func RegisterDiscoveredEdge(ctx context.Context, input DiscoveredEdge, ingressAvailable IngressCheck) (bool, error) {
	var created bool
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		id, inserted, err := store.InsertDiscoveredEdge(txCtx, input.OwnerUserID, input.NodeID, input.AccessToken, input.Runtime, input.Retryable)
		if err != nil || !inserted {
			return err
		}
		created = true
		if input.Runtime.Engine != EnginePingora {
			return nil
		}
		if input.OwnerUserID != 0 {
			if ingressAvailable == nil {
				return errors.New("owned edge enrollment requires an ingress port check")
			}
			available, err := ingressAvailable(txCtx, input.OwnerUserID, input.NodeID, id, store.DefaultTunnelIngressPort)
			if err != nil || !available {
				return err
			}
		}
		return store.SetDefaultTunnelIngress(txCtx, id)
	})
	return created && err == nil, err
}
