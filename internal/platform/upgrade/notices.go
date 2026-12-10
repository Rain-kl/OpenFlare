// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upgrade

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/platform/buildinfo"
)

const maxConfirmVersions = 100

var (
	// ErrInvalidVersionSelection indicates an empty or oversized version confirmation request.
	ErrInvalidVersionSelection = errors.New("invalid version selection")
	// ErrUpgradeNoticeNotFound indicates a referenced upgrade version does not exist or is not applied yet.
	ErrUpgradeNoticeNotFound = errors.New("upgrade version not found")
)

// NoticeItem describes an applied release whose upgrade modal has not yet been confirmed by an admin.
type NoticeItem struct {
	Version   string     `json:"version"`
	Title     string     `json:"title"`
	Summary   string     `json:"summary"`
	AppliedAt *time.Time `json:"applied_at,omitempty"`
}

// PendingNoticesResponse summarizes unconfirmed applied releases for administrator acknowledgement.
type PendingNoticesResponse struct {
	CurrentVersion string       `json:"current_version"`
	FromVersion    string       `json:"from_version"`
	Notices        []NoticeItem `json:"notices"`
}

// ConfirmNoticesRequest identifies applied versions confirmed in the post-upgrade admin modal.
type ConfirmNoticesRequest struct {
	Versions []string `json:"versions"`
}

// VersionHistoryItem describes a recorded platform release row for administrator inspection.
type VersionHistoryItem struct {
	ID          uint64     `json:"id"`
	Version     string     `json:"version"`
	Title       string     `json:"title"`
	Summary     string     `json:"summary"`
	IsApplied   bool       `json:"is_applied"`
	AppliedAt   *time.Time `json:"applied_at,omitempty"`
	ApplyError  string     `json:"apply_error"`
	IsConfirmed bool       `json:"is_confirmed"`
	ConfirmedBy uint64     `json:"confirmed_by"`
	ConfirmedAt *time.Time `json:"confirmed_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// VersionUpgradesResponse lists recorded platform version upgrades and runtime build metadata.
type VersionUpgradesResponse struct {
	CurrentVersion string               `json:"current_version"`
	BuildVersion   string               `json:"build_version"`
	BuildTime      string               `json:"build_time"`
	Items          []VersionHistoryItem `json:"items"`
}

// ListPendingUpgradeNotices returns applied versions that have not yet been confirmed by an admin.
func ListPendingUpgradeNotices(ctx context.Context) (PendingNoticesResponse, error) {
	gormDB := db.DB(ctx)
	if gormDB == nil {
		return PendingNoticesResponse{}, db.ErrDatabaseNotInitialized
	}

	var rows []model.AppVersion
	if err := gormDB.WithContext(ctx).Where("is_applied = ?", true).Find(&rows).Error; err != nil {
		return PendingNoticesResponse{}, fmt.Errorf("load applied app versions: %w", err)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return CompareVersions(rows[i].Version, rows[j].Version) < 0
	})

	notices := make([]NoticeItem, 0)
	earliestPending := ""
	for _, row := range rows {
		if row.IsConfirmed {
			continue
		}
		if earliestPending == "" {
			earliestPending = row.Version
		}
		notices = append(notices, NoticeItem{
			Version:   row.Version,
			Title:     row.Title,
			Summary:   row.Summary,
			AppliedAt: row.AppliedAt,
		})
	}

	return PendingNoticesResponse{
		CurrentVersion: resolveCurrentVersion(rows),
		FromVersion:    resolveFromVersion(rows, earliestPending),
		Notices:        notices,
	}, nil
}

// ConfirmUpgradeNotices marks the selected applied versions as confirmed by an administrator.
func ConfirmUpgradeNotices(ctx context.Context, adminUserID uint64, versions []string) error {
	uniqueVersions := normalizeUniqueVersions(versions)
	if len(uniqueVersions) == 0 || len(uniqueVersions) > maxConfirmVersions {
		return ErrInvalidVersionSelection
	}

	gormDB := db.DB(db.WithPrimaryReads(ctx))
	if gormDB == nil {
		return db.ErrDatabaseNotInitialized
	}

	var count int64
	if err := gormDB.WithContext(ctx).
		Model(&model.AppVersion{}).
		Where("version IN ? AND is_applied = ?", uniqueVersions, true).
		Count(&count).Error; err != nil {
		return fmt.Errorf("verify upgrade versions for confirmation: %w", err)
	}
	if int(count) != len(uniqueVersions) {
		return ErrUpgradeNoticeNotFound
	}

	now := time.Now().UTC()
	if err := gormDB.WithContext(ctx).
		Model(&model.AppVersion{}).
		Where("version IN ? AND is_confirmed = ?", uniqueVersions, false).
		Updates(map[string]any{
			"is_confirmed": true,
			"confirmed_by": adminUserID,
			colConfirmedAt: now,
			colUpdatedAt:   now,
		}).Error; err != nil {
		return fmt.Errorf("confirm upgrade versions: %w", err)
	}
	return nil
}

// ListVersionUpgrades returns all version upgrade records in descending SemVer order for admin inspection.
func ListVersionUpgrades(ctx context.Context) (VersionUpgradesResponse, error) {
	gormDB := db.DB(ctx)
	if gormDB == nil {
		return VersionUpgradesResponse{}, db.ErrDatabaseNotInitialized
	}

	var rows []model.AppVersion
	if err := gormDB.WithContext(ctx).Find(&rows).Error; err != nil {
		return VersionUpgradesResponse{}, fmt.Errorf("list app versions: %w", err)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return CompareVersions(rows[i].Version, rows[j].Version) > 0
	})

	items := make([]VersionHistoryItem, 0, len(rows))
	currentVersion := ""
	for _, row := range rows {
		if row.IsApplied && currentVersion == "" {
			currentVersion = row.Version
		}
		items = append(items, VersionHistoryItem{
			ID:          row.ID,
			Version:     row.Version,
			Title:       row.Title,
			Summary:     row.Summary,
			IsApplied:   row.IsApplied,
			AppliedAt:   row.AppliedAt,
			ApplyError:  row.ApplyError,
			IsConfirmed: row.IsConfirmed,
			ConfirmedBy: row.ConfirmedBy,
			ConfirmedAt: row.ConfirmedAt,
			CreatedAt:   row.CreatedAt,
		})
	}
	if currentVersion == "" {
		currentVersion = DisplayVersion(buildinfo.Version)
	}

	return VersionUpgradesResponse{
		CurrentVersion: currentVersion,
		BuildVersion:   buildinfo.Version,
		BuildTime:      buildinfo.BuildTime,
		Items:          items,
	}, nil
}

func resolveCurrentVersion(appliedAsc []model.AppVersion) string {
	if len(appliedAsc) > 0 {
		return appliedAsc[len(appliedAsc)-1].Version
	}
	return DisplayVersion(buildinfo.Version)
}

func resolveFromVersion(appliedAsc []model.AppVersion, earliestPending string) string {
	if earliestPending == "" {
		return ""
	}
	from := ""
	for _, row := range appliedAsc {
		if CompareVersions(row.Version, earliestPending) < 0 {
			from = row.Version
		}
	}
	return from
}

func normalizeUniqueVersions(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || slices.Contains(out, trimmed) {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}
