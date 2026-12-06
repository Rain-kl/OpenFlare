// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"

	"gorm.io/gorm"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// GetConfigVersionByVersion returns a config version by version string.
func GetConfigVersionByVersion(ctx context.Context, version string) (*ConfigVersionRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var cv ConfigVersionRow
	if err := conn.First(&cv, "version = ?", version).Error; err != nil {
		return nil, err
	}
	return &cv, nil
}

// GetActiveConfigVersionByEngine returns the active version for one release engine.
func GetActiveConfigVersionByEngine(ctx context.Context, engine string) (*ConfigVersionRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var version ConfigVersionRow
	if err := conn.
		Where("is_active = ? AND engine = ?", true, engine).
		Order("release_sequence desc, version desc").
		First(&version).Error; err != nil {
		return nil, err
	}
	return &version, nil
}

// GetActivePingoraConfigMetadata reads only the fields carried in a configuration manifest.
func GetActivePingoraConfigMetadata(ctx context.Context) (*ConfigVersionRow, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var version ConfigVersionRow
	err := conn.Select("version", "checksum", "engine", "release_sequence", "payload_checksum").
		Where("is_active = ? AND engine = ?", true, enginePingora).
		Order("release_sequence desc, version desc").Take(&version).Error
	return &version, err
}

const enginePingora = "pingora"

func assignPingoraReleaseSequence(tx *gorm.DB, version *ConfigVersionRow) error {
	var latest int64
	if err := tx.Model(&ConfigVersionRow{}).Where("engine = ?", enginePingora).
		Select("COALESCE(MAX(release_sequence), 0)").Scan(&latest).Error; err != nil {
		return err
	}
	version.ReleaseSequence = latest + 1
	return nil
}
