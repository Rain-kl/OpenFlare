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
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const maxConfirmVersions = 100

var (
	// ErrInvalidNoticeSelection indicates an empty or oversized version confirmation request.
	ErrInvalidNoticeSelection = errors.New("invalid version notice selection")
	// ErrConsentRequired indicates a mandatory consent notice was submitted without acceptance.
	ErrConsentRequired = errors.New("explicit consent acceptance is required")
	// ErrNoticeNotFound indicates a referenced version notice does not exist or is not applied yet.
	ErrNoticeNotFound = errors.New("version notice not found")
	// ErrNoticeForbidden indicates a non-admin attempted to confirm an admin-scoped notice.
	ErrNoticeForbidden = errors.New("administrator permission required to confirm this notice")
)

// NoticeItem represents an unconfirmed release upgrade or consent notice for the current user.
type NoticeItem struct {
	Version        string     `json:"version"`
	Title          string     `json:"title"`
	Summary        string     `json:"summary"`
	NoticeKind     string     `json:"notice_kind"`
	NoticeScope    string     `json:"notice_scope"`
	RequireConsent bool       `json:"require_consent"`
	AppliedAt      *time.Time `json:"applied_at,omitempty"`
}

// PendingNoticesResponse summarizes pending post-upgrade and consent notices for the active session.
type PendingNoticesResponse struct {
	CurrentVersion string       `json:"current_version"`
	FromVersion    string       `json:"from_version"`
	Notices        []NoticeItem `json:"notices"`
}

// VersionHistoryItem describes a recorded platform release row for administrator inspection.
type VersionHistoryItem struct {
	ID             uint64     `json:"id"`
	Version        string     `json:"version"`
	Title          string     `json:"title"`
	Summary        string     `json:"summary"`
	NoticeKind     string     `json:"notice_kind"`
	NoticeScope    string     `json:"notice_scope"`
	RequireConsent bool       `json:"require_consent"`
	IsApplied      bool       `json:"is_applied"`
	AppliedAt      *time.Time `json:"applied_at,omitempty"`
	ApplyError     string     `json:"apply_error"`
	IsConfirmed    bool       `json:"is_confirmed"`
	ConfirmedBy    uint64     `json:"confirmed_by"`
	ConfirmedAt    *time.Time `json:"confirmed_at,omitempty"`
	AckCount       int64      `json:"ack_count"`
	CreatedAt      time.Time  `json:"created_at"`
}

// VersionUpgradesResponse lists recorded platform version upgrades and runtime build metadata.
type VersionUpgradesResponse struct {
	CurrentVersion string               `json:"current_version"`
	BuildVersion   string               `json:"build_version"`
	BuildTime      string               `json:"build_time"`
	Items          []VersionHistoryItem `json:"items"`
}

// ConfirmNoticesRequest records acknowledgement or consent for one or more applied versions.
type ConfirmNoticesRequest struct {
	Versions []string `json:"versions"`
	Accepted bool     `json:"accepted"`
}

// ListPendingNotices returns unconfirmed applied notices visible to the given user.
func ListPendingNotices(ctx context.Context, userID uint64, isAdmin bool) (PendingNoticesResponse, error) {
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

	ackedVersions, err := loadUserAckedVersions(ctx, gormDB, userID)
	if err != nil {
		return PendingNoticesResponse{}, err
	}

	notices := make([]NoticeItem, 0)
	var earliestUpgradeVersion string
	for _, row := range rows {
		if !isNoticePendingForUser(row, isAdmin, ackedVersions) {
			continue
		}
		if row.NoticeKind == model.AppVersionNoticeUpgrade && earliestUpgradeVersion == "" {
			earliestUpgradeVersion = row.Version
		}
		notices = append(notices, NoticeItem{
			Version:        row.Version,
			Title:          row.Title,
			Summary:        row.Summary,
			NoticeKind:     row.NoticeKind,
			NoticeScope:    row.NoticeScope,
			RequireConsent: row.RequireConsent,
			AppliedAt:      row.AppliedAt,
		})
	}

	return PendingNoticesResponse{
		CurrentVersion: resolveCurrentVersion(rows),
		FromVersion:    resolveFromVersion(rows, earliestUpgradeVersion),
		Notices:        notices,
	}, nil
}

// ConfirmNotices persists user acknowledgement (and admin global confirmation for admin-scoped notices).
func ConfirmNotices(ctx context.Context, userID uint64, isAdmin bool, req ConfirmNoticesRequest) error {
	versions := normalizeUniqueVersions(req.Versions)
	if len(versions) == 0 || len(versions) > maxConfirmVersions {
		return ErrInvalidNoticeSelection
	}

	gormDB := db.DB(db.WithPrimaryReads(ctx))
	if gormDB == nil {
		return db.ErrDatabaseNotInitialized
	}

	var rows []model.AppVersion
	if err := gormDB.WithContext(ctx).
		Where("version IN ? AND is_applied = ?", versions, true).
		Find(&rows).Error; err != nil {
		return fmt.Errorf("load version notices for confirmation: %w", err)
	}
	if len(rows) != len(versions) {
		return ErrNoticeNotFound
	}

	for _, row := range rows {
		if row.NoticeScope == model.AppVersionScopeAdmin && !isAdmin {
			return ErrNoticeForbidden
		}
		if row.RequireConsent && !req.Accepted {
			return ErrConsentRequired
		}
	}

	now := time.Now().UTC()
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		txDB := db.DB(txCtx)
		for _, row := range rows {
			ack := model.AppVersionAck{
				Version:     row.Version,
				UserID:      userID,
				Accepted:    true,
				ConfirmedAt: now,
			}
			if err := txDB.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "version"}, {Name: "user_id"}},
				DoUpdates: clause.AssignmentColumns([]string{"accepted", colConfirmedAt}),
			}).Create(&ack).Error; err != nil {
				return fmt.Errorf("persist version ack %s: %w", row.Version, err)
			}

			if isAdmin && row.NoticeScope == model.AppVersionScopeAdmin && !row.IsConfirmed {
				if err := txDB.Model(&model.AppVersion{}).
					Where("id = ?", row.ID).
					Updates(map[string]any{
						"is_confirmed": true,
						"confirmed_by": userID,
						colConfirmedAt: now,
						colUpdatedAt:   now,
					}).Error; err != nil {
					return fmt.Errorf("confirm admin version %s: %w", row.Version, err)
				}
			}
		}
		return nil
	})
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

	ackCounts, err := loadAckCountsByVersion(ctx, gormDB)
	if err != nil {
		return VersionUpgradesResponse{}, err
	}

	items := make([]VersionHistoryItem, 0, len(rows))
	currentVersion := ""
	for _, row := range rows {
		if row.IsApplied && currentVersion == "" {
			currentVersion = row.Version
		}
		items = append(items, VersionHistoryItem{
			ID:             row.ID,
			Version:        row.Version,
			Title:          row.Title,
			Summary:        row.Summary,
			NoticeKind:     row.NoticeKind,
			NoticeScope:    row.NoticeScope,
			RequireConsent: row.RequireConsent,
			IsApplied:      row.IsApplied,
			AppliedAt:      row.AppliedAt,
			ApplyError:     row.ApplyError,
			IsConfirmed:    row.IsConfirmed,
			ConfirmedBy:    row.ConfirmedBy,
			ConfirmedAt:    row.ConfirmedAt,
			AckCount:       ackCounts[row.Version],
			CreatedAt:      row.CreatedAt,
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

func loadUserAckedVersions(ctx context.Context, gormDB *gorm.DB, userID uint64) (map[string]bool, error) {
	if userID == 0 {
		return map[string]bool{}, nil
	}
	var acks []model.AppVersionAck
	if err := gormDB.WithContext(ctx).
		Where("user_id = ? AND accepted = ?", userID, true).
		Find(&acks).Error; err != nil {
		return nil, fmt.Errorf("load user version acks: %w", err)
	}
	out := make(map[string]bool, len(acks))
	for _, ack := range acks {
		out[ack.Version] = true
	}
	return out, nil
}

func loadAckCountsByVersion(ctx context.Context, gormDB *gorm.DB) (map[string]int64, error) {
	type countRow struct {
		Version string
		Total   int64
	}
	var counts []countRow
	if err := gormDB.WithContext(ctx).
		Model(&model.AppVersionAck{}).
		Select("version, COUNT(*) AS total").
		Where("accepted = ?", true).
		Group("version").
		Scan(&counts).Error; err != nil {
		return nil, fmt.Errorf("count version acks: %w", err)
	}
	out := make(map[string]int64, len(counts))
	for _, row := range counts {
		out[row.Version] = row.Total
	}
	return out, nil
}

func isNoticePendingForUser(row model.AppVersion, isAdmin bool, acked map[string]bool) bool {
	if !row.IsApplied || row.NoticeKind == model.AppVersionNoticeSilent {
		return false
	}
	switch row.NoticeScope {
	case model.AppVersionScopeAllUsers:
		return !acked[row.Version]
	default:
		return isAdmin && !row.IsConfirmed
	}
}

func resolveCurrentVersion(appliedAsc []model.AppVersion) string {
	if len(appliedAsc) > 0 {
		return appliedAsc[len(appliedAsc)-1].Version
	}
	return DisplayVersion(buildinfo.Version)
}

func resolveFromVersion(appliedAsc []model.AppVersion, earliestUpgrade string) string {
	if earliestUpgrade == "" {
		return ""
	}
	from := ""
	for _, row := range appliedAsc {
		if row.NoticeKind == model.AppVersionNoticeConsent {
			continue
		}
		if CompareVersions(row.Version, earliestUpgrade) < 0 {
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
