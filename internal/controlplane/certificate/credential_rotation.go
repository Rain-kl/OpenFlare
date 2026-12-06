// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package certificate

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/certificate/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// PrepareTLSKeyRotation validates replacements for this module’s stored key_pem values.
func PrepareTLSKeyRotation(ctx context.Context, prefix string, rewrap func(string) (string, error)) (db.CredentialRotation, error) {
	return store.PrepareTLSKeyRotation(ctx, prefix, rewrap)
}

// PrepareACMEKeyRotation validates replacements for this module’s stored private_key values.
func PrepareACMEKeyRotation(ctx context.Context, prefix string, rewrap func(string) (string, error)) (db.CredentialRotation, error) {
	return store.PrepareACMEKeyRotation(ctx, prefix, rewrap)
}
