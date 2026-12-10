// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upgrade

import (
	"context"
	"fmt"
	"sync"

	"gorm.io/gorm"
)

const postgresUpgradeAdvisoryLockID int64 = 791082341

var sqliteProcessMu sync.Mutex

func acquireUpgradeLock(ctx context.Context, gormDB *gorm.DB) (func(), error) {
	if gormDB.Name() != "postgres" {
		sqliteProcessMu.Lock()
		return sqliteProcessMu.Unlock, nil
	}

	sqlDB, err := gormDB.DB()
	if err != nil {
		return nil, fmt.Errorf("load sql db for upgrade lock: %w", err)
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire connection for upgrade lock: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", postgresUpgradeAdvisoryLockID); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("acquire postgres upgrade advisory lock: %w", err)
	}

	return func() {
		unlockCtx := context.WithoutCancel(ctx)
		_, _ = conn.ExecContext(unlockCtx, "SELECT pg_advisory_unlock($1)", postgresUpgradeAdvisoryLockID)
		_ = conn.Close()
	}, nil
}
