// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// PrepareAuthorizationRotation validates replacements for this module’s stored authorization values.
func PrepareAuthorizationRotation(ctx context.Context, prefix string, rewrap func(string) (string, error)) (db.CredentialRotation, error) {
	return db.PrepareCredentialRotation(ctx, (model.CFConnection{}).TableName(), "authorization", prefix, rewrap)
}
