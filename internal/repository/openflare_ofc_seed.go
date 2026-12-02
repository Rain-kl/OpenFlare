// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"fmt"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// ClaimOFCArchiveSeed grants one background seed attempt per group and immutable deployment.
func ClaimOFCArchiveSeed(ctx context.Context, group string, deploymentID uint, lifetime time.Duration) (bool, error) {
	if db.Redis == nil {
		return false, nil
	}
	key := db.PrefixedKey(fmt.Sprintf("ofc:archive_seed:%s:%d", group, deploymentID))
	return db.Redis.SetNX(ctx, key, "1", lifetime).Result()
}
