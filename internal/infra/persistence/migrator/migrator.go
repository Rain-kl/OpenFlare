// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package migrator 提供数据库迁移功能
package migrator

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/pressly/goose/v3"
	"gorm.io/gorm"
)

// migrationFS contains SQL migrations under goose/<dialect>.
//
//go:embed goose/postgres/*.sql goose/sqlite/*.sql
var migrationFS embed.FS

func dbType() string {
	if !config.Config.Database.Enabled {
		return "SQLite"
	}
	return "PostgreSQL"
}

const (
	dialectSqlite   = "sqlite3"
	dialectPostgres = "postgres"
	// zoneImportSQLVersion is the goose SQL marker after of_zones creation and
	// before drop of legacy route domain columns. Zone data import runs only
	// while DB version is in [zoneImportSQLVersion, zoneDropLegacySQLVersion).
	zoneImportSQLVersion     int64 = 202607120002
	zoneDropLegacySQLVersion int64 = 202607130001
	computeAdoptSQLVersion   int64 = 202612020012
	computeRetireSQLVersion  int64 = 202612020013
)

// Report describes the database migration state observed during startup.
type Report struct {
	Backend string
	Enabled bool
	Version int64
	Applied bool
}

func gooseDialect() string {
	if !config.Config.Database.Enabled {
		return dialectSqlite
	}
	return dialectPostgres
}

func migrationDir() string {
	if !config.Config.Database.Enabled {
		return "goose/sqlite"
	}
	return "goose/postgres"
}

// Migrate 执行数据库迁移：全部结构变更走 goose SQL；Zone 历史域名导入在 SQL 之后自动执行。
func Migrate() Report {
	backend := dbType()
	report, err := runRelationalMigrations(db.DB(context.Background()), backend, gooseDialect(), migrationDir())
	if err != nil {
		log.Fatalf("[%s] %v\n", backend, err)
	}
	clearSystemConfigCache(backend)
	log.Printf("[%s] goose migrate success\n", backend)
	return report
}

func runRelationalMigrations(gormDB *gorm.DB, backend, dialect, dir string) (Report, error) {
	if gormDB == nil {
		return Report{}, errors.New("database not initialized")
	}

	sqlDB, err := gormDB.DB()
	if err != nil {
		return Report{}, fmt.Errorf("load sql db failed: %w", err)
	}

	goose.SetBaseFS(migrationFS)
	if err := goose.SetDialect(dialect); err != nil {
		return Report{}, fmt.Errorf("set goose dialect failed: %w", err)
	}
	if err := resyncGooseVersionSequence(sqlDB, dialect); err != nil {
		return Report{}, fmt.Errorf("resync goose_db_version sequence failed: %w", err)
	}
	previousVersion, err := goose.GetDBVersion(sqlDB)
	if err != nil {
		return Report{}, fmt.Errorf("get goose version failed: %w", err)
	}

	// 1) SQL up to zone-import marker (includes of_zones DDL; still has legacy columns).
	if err := goose.UpTo(sqlDB, dir, zoneImportSQLVersion); err != nil {
		return Report{}, fmt.Errorf("goose migrate (up to zone import) failed: %w", err)
	}
	// 2) Import legacy domains only during the one-time upgrade window.
	if err := maybeImportZoneDomains(sqlDB, backend, dialect); err != nil {
		return Report{}, fmt.Errorf("zone domain import failed: %w", err)
	}
	// 3) Adopt legacy Compute active releases before dropping legacy release columns.
	if err := goose.UpTo(sqlDB, dir, computeAdoptSQLVersion); err != nil {
		return Report{}, fmt.Errorf("goose migrate (up to compute target adoption) failed: %w", err)
	}
	if err := verifyComputeTakeover(sqlDB, backend); err != nil {
		return Report{}, fmt.Errorf("compute release takeover failed: %w", err)
	}
	// 4) Remaining SQL (retire legacy Compute columns, later migrations).
	if err := goose.Up(sqlDB, dir); err != nil {
		return Report{}, fmt.Errorf("goose migrate failed: %w", err)
	}

	currentVersion, err := goose.GetDBVersion(sqlDB)
	if err != nil {
		return Report{}, fmt.Errorf("get migrated goose version failed: %w", err)
	}

	return Report{
		Backend: backend,
		Enabled: true,
		Version: currentVersion,
		Applied: currentVersion != previousVersion,
	}, nil
}

// maybeImportZoneDomains runs legacy→Zone import only when the DB is still in the
// pre-drop upgrade window. After 202607130001 is applied, this is a no-op and is
// not executed on normal restarts.
func maybeImportZoneDomains(sqlDB *sql.DB, backend, dialect string) error {
	version, err := goose.GetDBVersion(sqlDB)
	if err != nil {
		return fmt.Errorf("get goose db version: %w", err)
	}
	if version < zoneImportSQLVersion || version >= zoneDropLegacySQLVersion {
		return nil
	}

	ctx := context.Background()
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin zone import transaction: %w", err)
	}
	report, err := ImportZoneLegacyTx(ctx, tx, dialect == dialectPostgres)
	if err != nil {
		_ = tx.Rollback()
		return report.LogAndReturn(err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit zone import: %w", err)
	}
	if report.Zones > 0 || report.Domains > 0 {
		log.Printf(
			"[%s] imported zone domains automatically: zones=%d domains=%d\n",
			backend, report.Zones, report.Domains,
		)
	}
	return nil
}

func verifyComputeTakeover(sqlDB *sql.DB, backend string) error {
	version, err := goose.GetDBVersion(sqlDB)
	if err != nil {
		return fmt.Errorf("get goose db version: %w", err)
	}
	if version < computeAdoptSQLVersion || version >= computeRetireSQLVersion {
		return nil
	}
	ctx := context.Background()
	rows, err := sqlDB.QueryContext(ctx, `SELECT p.id, p.owner_user_id, p.active_deployment_id
		FROM of_compute_projects AS p
		WHERE p.active_deployment_id IS NOT NULL
		  AND NOT EXISTS (
			  SELECT 1 FROM of_compute_targets AS t
			  WHERE t.project_id = p.id AND t.region_id = 0
		  )
		ORDER BY p.id
		LIMIT 5`)
	if err != nil {
		return fmt.Errorf("verify compute takeover: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var blocked []string
	for rows.Next() {
		var projectID, ownerID, deploymentID uint64
		if scanErr := rows.Scan(&projectID, &ownerID, &deploymentID); scanErr != nil {
			return fmt.Errorf("scan blocked compute project: %w", scanErr)
		}
		blocked = append(blocked, fmt.Sprintf("project=%d(owner=%d,active_deployment=%d)", projectID, ownerID, deploymentID))
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read blocked compute projects: %w", err)
	}
	if len(blocked) > 0 {
		return fmt.Errorf("[%s] active Compute projects cannot be safely adopted (ambiguous owner_user_id or missing package): %v", backend, blocked)
	}
	return nil
}

// resyncGooseVersionSequence 修复 PostgreSQL 下 goose_db_version.id 自增序列落后于
// MAX(id) 的问题（常见于从 dump 恢复或历史迁移以显式 id 复制数据后）。
func resyncGooseVersionSequence(sqlDB *sql.DB, dialect string) error {
	if dialect != dialectPostgres {
		return nil
	}

	ctx := context.Background()
	var exists bool
	if err := sqlDB.QueryRowContext(ctx,
		"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name='goose_db_version')",
	).Scan(&exists); err != nil {
		return fmt.Errorf("check goose_db_version existence failed: %w", err)
	}
	if !exists {
		return nil
	}

	const resyncSQL = `SELECT setval(
		pg_get_serial_sequence('goose_db_version', 'id'),
		GREATEST(COALESCE((SELECT MAX(id) FROM goose_db_version), 1), 1),
		(SELECT MAX(id) IS NOT NULL FROM goose_db_version)
	)`
	if _, err := sqlDB.ExecContext(ctx, resyncSQL); err != nil {
		return fmt.Errorf("setval goose_db_version sequence failed: %w", err)
	}
	return nil
}

func clearSystemConfigCache(backend string) {
	if err := repository.InvalidateAllSystemConfigCaches(context.Background()); err != nil {
		log.Printf("[%s] clear system config cache failed: %v\n", backend, err)
	}
}
