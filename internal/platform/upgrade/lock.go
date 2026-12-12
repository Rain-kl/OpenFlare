// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upgrade

import (
	"context"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const postgresUpgradeAdvisoryLockID int64 = 791082341

var sqliteProcessMu sync.Mutex

// AcquireStartupLock serializes schema migrations and app version reconciliation.
// Callers release it after each phase, before acquiring it for the next one.
func AcquireStartupLock(ctx context.Context, gormDB *gorm.DB) (func(), error) {
	if gormDB.Name() != "postgres" {
		sqliteProcessMu.Lock()
		return sqliteProcessMu.Unlock, nil
	}

	// Goose and app upgrades use the primary pool. A session lock borrowed
	// from it would deadlock those operations with MaxOpenConns == 1.
	primary, ok := gormDB.Dialector.(*postgres.Dialector)
	if !ok || primary.DSN == "" {
		return nil, fmt.Errorf("missing primary PostgreSQL DSN for upgrade lock")
	}
	conn, err := pgx.Connect(ctx, primary.DSN)
	if err != nil {
		return nil, fmt.Errorf("acquire connection for upgrade lock: %w", err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", postgresUpgradeAdvisoryLockID); err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("acquire postgres upgrade advisory lock: %w", err)
	}

	return func() {
		unlockCtx := context.WithoutCancel(ctx)
		_, _ = conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", postgresUpgradeAdvisoryLockID)
		_ = conn.Close(unlockCtx)
	}, nil
}
