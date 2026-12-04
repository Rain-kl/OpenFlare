// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// PrepareTLSKeyRotation validates replacements for this module’s stored key_pem values.
func PrepareTLSKeyRotation(ctx context.Context, prefix string, rewrap func(string) (string, error)) (db.CredentialRotation, error) {
	return db.PrepareCredentialRotation(ctx, (model.TLSCertificate{}).TableName(), "key_pem", prefix, rewrap)
}

// PrepareACMEKeyRotation validates replacements for this module’s stored private_key values.
func PrepareACMEKeyRotation(ctx context.Context, prefix string, rewrap func(string) (string, error)) (db.CredentialRotation, error) {
	return db.PrepareCredentialRotation(ctx, (model.AcmeAccount{}).TableName(), "private_key", prefix, rewrap)
}
