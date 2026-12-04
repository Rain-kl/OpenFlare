// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package pointing manages DNS records for linked sites and connection references.
package pointing

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing/internal/store"
)

// RemoveUnusedAccountConnection validates references and clears the connection in the caller's transaction.
func RemoveUnusedAccountConnection(ctx context.Context, accountID uint) (bool, error) {
	return store.RemoveUnusedAccountConnection(ctx, accountID)
}
