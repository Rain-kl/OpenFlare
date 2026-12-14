// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package networkquality

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/internal/store"
)

// VersionTokens identifies the active versions of measured matrix and AS topology datasets.
type VersionTokens = store.VersionTokens

// CurrentVersionTokens returns the process-local cached version tokens without network I/O.
func CurrentVersionTokens() VersionTokens {
	return store.CurrentVersionTokens()
}

// SyncVersionTokens synchronizes local version tokens against Redis (or returns local tokens when Redis is disabled).
func SyncVersionTokens(ctx context.Context) VersionTokens {
	return store.SyncVersionTokens(ctx)
}

// ResetVersionStateForTest stops any active version listener and clears local version tokens.
func ResetVersionStateForTest() {
	store.ResetVersionStateForTest()
}
