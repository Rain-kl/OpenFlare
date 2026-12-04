// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package security

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// ListPoWPolicies returns independently configured site PoW policies.
func ListPoWPolicies(ctx context.Context) ([]model.OpenFlarePoWPolicy, error) {
	return store.ListPoWPolicies(ctx)
}

// GetPoWPolicy returns a site's stored policy if configured.
func GetPoWPolicy(ctx context.Context, routeID uint) (*model.OpenFlarePoWPolicy, error) {
	return store.GetPoWPolicy(ctx, routeID)
}

// SavePoWPolicy replaces a site's PoW policy.
func SavePoWPolicy(ctx context.Context, policy model.OpenFlarePoWPolicy) error {
	return SetPoWPolicy(ctx, policy, false)
}

// SetPoWPolicy updates a site's PoW policy inside a route-locked transaction, optionally preserving config.
func SetPoWPolicy(ctx context.Context, policy model.OpenFlarePoWPolicy, preserveConfig bool) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if _, err := cpsite.LockRoute(txCtx, policy.RouteID); err != nil {
			return err
		}
		return store.UpsertPoWPolicyInTx(txCtx, policy, preserveConfig)
	})
}

// DeletePoWPolicyByRouteID removes any PoW policy bound to routeID.
func DeletePoWPolicyByRouteID(ctx context.Context, routeID uint) error {
	return store.DeletePoWPolicyByRouteID(ctx, routeID)
}
