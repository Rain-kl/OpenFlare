// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
)

// CheckPolicyAliasRoutes checks proposed CNAME targets against the current delegation domain and pointing groups.
func CheckPolicyAliasRoutes(ctx context.Context, id uint, targets []string) error {
	return cpdns.CheckAliasRoutes(ctx, snapshotSettings(ctx).DelegationDomain, id, targets, nil)
}

// CheckAliasPublication checks the proposed action before storing an enabled policy.
func CheckAliasPublication(ctx context.Context, id uint, targets []string) error {
	if err := CheckPolicyAliasRoutes(ctx, id, targets); err != nil {
		return err
	}
	return cpdns.CheckAliasWorkers(ctx, websocket.DNSInstanceSupportsAliases)
}
