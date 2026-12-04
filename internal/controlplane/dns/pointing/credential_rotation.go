// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package pointing

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// PrepareAuthorizationRotation validates replacements for this module’s stored authorization values.
func PrepareAuthorizationRotation(ctx context.Context, prefix string, rewrap func(string) (string, error)) (db.CredentialRotation, error) {
	return store.PrepareAuthorizationRotation(ctx, prefix, rewrap)
}
