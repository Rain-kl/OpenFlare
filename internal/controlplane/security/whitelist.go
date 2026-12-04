// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package security

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// ListWAFWhitelist returns global whitelist entries in creation order.
func ListWAFWhitelist(ctx context.Context) ([]model.OpenFlareWAFWhitelistEntry, error) {
	return store.ListWAFWhitelist(ctx)
}

// SaveWAFWhitelistEntry creates an entry or updates one at entry.ID.
func SaveWAFWhitelistEntry(ctx context.Context, entry *model.OpenFlareWAFWhitelistEntry) error {
	return store.SaveWAFWhitelistEntry(ctx, entry)
}

// DeleteWAFWhitelistEntry removes an entry from the global whitelist.
func DeleteWAFWhitelistEntry(ctx context.Context, id uint) error {
	return store.DeleteWAFWhitelistEntry(ctx, id)
}
