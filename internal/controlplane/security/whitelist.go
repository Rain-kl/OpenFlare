// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
)

// WAFWhitelistEntry exempts requests whose domain and path match.
type WAFWhitelistEntry = store.WAFWhitelistEntry // @name model.OpenFlareWAFWhitelistEntry

// ListWAFWhitelist returns global whitelist entries in creation order.
func ListWAFWhitelist(ctx context.Context) ([]WAFWhitelistEntry, error) {
	return store.ListWAFWhitelist(ctx)
}

// SaveWAFWhitelistEntry creates an entry or updates one at entry.ID.
func SaveWAFWhitelistEntry(ctx context.Context, entry *WAFWhitelistEntry) error {
	return store.SaveWAFWhitelistEntry(ctx, entry)
}

// DeleteWAFWhitelistEntry removes an entry from the global whitelist.
func DeleteWAFWhitelistEntry(ctx context.Context, id uint) error {
	return store.DeleteWAFWhitelistEntry(ctx, id)
}
