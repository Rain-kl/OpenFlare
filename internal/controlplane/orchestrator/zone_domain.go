// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package orchestrator

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// DeleteUnlinkedDomain removes an unbound domain and its local pointing membership in one transaction.
func DeleteUnlinkedDomain(ctx context.Context, zoneID, domainID uint) (bool, error) {
	var deleted bool
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		removed, err := site.DeleteUnlinkedDomain(txCtx, zoneID, domainID)
		if err != nil || !removed {
			return err
		}
		if err := pointing.DeleteDomainBinding(txCtx, domainID); err != nil {
			return err
		}
		deleted = true
		return nil
	})
	return deleted && err == nil, err
}
