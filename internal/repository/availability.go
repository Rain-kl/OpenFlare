// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// Available reports whether the primary relational database is initialized.
// Application layers use it to short-circuit background work without reaching
// into the persistence package directly.
func Available(ctx context.Context) bool {
	return db.DB(ctx) != nil
}
