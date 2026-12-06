// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// PrepareTLSKeyRotation validates replacements for this module’s stored key_pem values.
func PrepareTLSKeyRotation(ctx context.Context, prefix string, rewrap func(string) (string, error)) (db.CredentialRotation, error) {
	return db.PrepareCredentialRotation(ctx, (tlsCertificateRow{}).TableName(), "key_pem", prefix, rewrap)
}

// PrepareACMEKeyRotation validates replacements for this module’s stored private_key values.
func PrepareACMEKeyRotation(ctx context.Context, prefix string, rewrap func(string) (string, error)) (db.CredentialRotation, error) {
	return db.PrepareCredentialRotation(ctx, (acmeAccountRow{}).TableName(), "private_key", prefix, rewrap)
}
