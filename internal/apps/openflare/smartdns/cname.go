// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
)

// CheckAliasPublication checks the proposed action before storing an enabled policy.
func CheckAliasPublication(ctx context.Context, id uint, targets []string) error {
	if err := cpdns.CheckAliasRoutes(ctx, snapshotSettings(ctx).DelegationDomain, id, targets, nil); err != nil {
		return err
	}
	return cpdns.CheckAliasWorkers(ctx, websocket.DNSInstanceSupportsAliases)
}
