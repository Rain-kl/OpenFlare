// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package orchestrator

import (
	"context"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
)

// DeleteProxyRouteAndUnbind removes a proxy route, clears its domain bindings, and cleans up attached PoW policies atomically.
func DeleteProxyRouteAndUnbind(ctx context.Context, id uint) error {
	return cpsite.DeleteRouteAndUnbindWithCleanup(ctx, id, cpsecurity.DeletePoWPolicyByRouteID)
}
