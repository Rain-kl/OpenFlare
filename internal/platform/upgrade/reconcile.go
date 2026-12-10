// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upgrade

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/platform/buildinfo"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

const (
	colApplyError  = "apply_error"
	colConfirmedAt = "confirmed_at"
	colUpdatedAt   = "updated_at"
)

// Options configures startup version reconciliation.
type Options struct {
	BuildVersion string
	FreshInstall bool
	Registry     *Registry
}

// ReconcileReport summarizes version actions performed during startup.
type ReconcileReport struct {
	CurrentVersion  string
	AppliedVersions []string
	SkippedFuture   []string
}

// Reconcile executes pending platform version upgrades in ascending SemVer order.
func Reconcile(ctx context.Context, opts Options) (ReconcileReport, error) {
	gormDB := db.DB(db.WithPrimaryReads(ctx))
	if gormDB == nil {
		return ReconcileReport{}, db.ErrDatabaseNotInitialized
	}

	unlock, err := acquireUpgradeLock(ctx, gormDB)
	if err != nil {
		return ReconcileReport{}, err
	}
	defer unlock()

	if opts.FreshInstall {
		if err := markFreshInstallRows(ctx, gormDB); err != nil {
			return ReconcileReport{}, err
		}
	}

	var rows []model.AppVersion
	if err := gormDB.WithContext(ctx).Find(&rows).Error; err != nil {
		return ReconcileReport{}, fmt.Errorf("load app versions: %w", err)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return CompareVersions(rows[i].Version, rows[j].Version) < 0
	})

	registry := opts.Registry
	if registry == nil {
		registry = defaultRegistry
	}
	buildVersion := opts.BuildVersion
	if strings.TrimSpace(buildVersion) == "" {
		buildVersion = buildinfo.Version
	}

	var report ReconcileReport
	for i := range rows {
		row := &rows[i]
		if row.IsApplied {
			report.CurrentVersion = row.Version
			continue
		}
		if !withinBuildCeiling(row.Version, buildVersion) {
			logger.WarnF(ctx, "[Upgrade] Skipping version %s newer than binary build %s", row.Version, buildVersion)
			report.SkippedFuture = append(report.SkippedFuture, row.Version)
			continue
		}
		if err := applySingleVersion(ctx, gormDB, registry, row); err != nil {
			return report, err
		}
		report.CurrentVersion = row.Version
		report.AppliedVersions = append(report.AppliedVersions, row.Version)
	}

	if len(report.AppliedVersions) > 0 {
		logger.InfoF(ctx, "[Upgrade] Applied %d version(s): %s (current: %s)", len(report.AppliedVersions), strings.Join(report.AppliedVersions, ", "), report.CurrentVersion)
	}
	return report, nil
}

func markFreshInstallRows(ctx context.Context, gormDB *gorm.DB) error {
	now := time.Now().UTC()
	if err := gormDB.WithContext(ctx).
		Model(&model.AppVersion{}).
		Where("is_applied = ?", false).
		Updates(map[string]any{
			"is_applied":  true,
			"applied_at":  now,
			colApplyError: "",
			colUpdatedAt:  now,
		}).Error; err != nil {
		return fmt.Errorf("mark fresh install app versions applied: %w", err)
	}
	if err := gormDB.WithContext(ctx).
		Model(&model.AppVersion{}).
		Where("notice_kind <> ? AND is_confirmed = ?", model.AppVersionNoticeConsent, false).
		Updates(map[string]any{
			"is_confirmed": true,
			colConfirmedAt: now,
			colUpdatedAt:   now,
		}).Error; err != nil {
		return fmt.Errorf("mark fresh install app versions confirmed: %w", err)
	}
	return nil
}

func applySingleVersion(ctx context.Context, gormDB *gorm.DB, registry *Registry, row *model.AppVersion) error {
	if step, ok := registry.Lookup(row.Version); ok {
		logger.InfoF(ctx, "[Upgrade] Running upgrade step for version %s (%s)", row.Version, step.Description)
		if err := step.Run(ctx); err != nil {
			recordApplyError(ctx, gormDB, row.ID, err.Error())
			return fmt.Errorf("apply upgrade step %s: %w", row.Version, err)
		}
	}

	now := time.Now().UTC()
	if err := gormDB.WithContext(ctx).
		Model(&model.AppVersion{}).
		Where("id = ?", row.ID).
		Updates(map[string]any{
			"is_applied":  true,
			"applied_at":  now,
			colApplyError: "",
			colUpdatedAt:  now,
		}).Error; err != nil {
		return fmt.Errorf("mark version %s applied: %w", row.Version, err)
	}
	row.IsApplied = true
	row.AppliedAt = &now
	row.ApplyError = ""
	return nil
}

func recordApplyError(ctx context.Context, gormDB *gorm.DB, id uint64, message string) {
	if err := gormDB.WithContext(ctx).
		Model(&model.AppVersion{}).
		Where("id = ? AND is_applied = ?", id, false).
		Updates(map[string]any{
			colApplyError: message,
			colUpdatedAt:  time.Now().UTC(),
		}).Error; err != nil {
		logger.ErrorF(ctx, "[Upgrade] Failed to persist apply error for version id=%d: %v", id, err)
	}
}
