// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"fmt"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

const edgeSnapshotAuthor = "system:edge-snapshot"

// GetEdgeSnapshotState reads the latest committed source revision from the primary.
func GetEdgeSnapshotState(ctx context.Context) (SnapshotState, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	var state SnapshotState
	if conn == nil {
		return state, db.ErrDatabaseNotInitialized
	}
	err := conn.First(&state, 1).Error
	return state, err
}

// CommitSnapshot publishes a compiled snapshot only while its source revision
// is current. Concurrent compilations of the same revision cannot replace it.
func CommitSnapshot(ctx context.Context, revision int64, version *ConfigVersionRow) (bool, error) {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if conn == nil {
		return false, db.ErrDatabaseNotInitialized
	}
	changed := false
	err := conn.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&SnapshotState{}).
			Where("id = 1 AND source_revision = ? AND compiled_revision < ?", revision, revision).
			UpdateColumn("compiled_revision", revision)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}

		var active ConfigVersionRow
		result = tx.Select("payload_checksum").
			Where("is_active = ? AND engine = ?", true, enginePingora).Limit(1).Find(&active)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 0 && active.PayloadChecksum == version.PayloadChecksum {
			return nil
		}
		if err := tx.Model(&ConfigVersionRow{}).Where("is_active = ?", true).Update("is_active", false).Error; err != nil {
			return err
		}
		if err := assignPingoraReleaseSequence(tx, version); err != nil {
			return err
		}
		version.Engine = enginePingora
		version.IsActive = true
		version.CreatedBy = edgeSnapshotAuthor
		version.Version = fmt.Sprintf("edge-live-r%d", version.ReleaseSequence)
		if err := tx.Create(version).Error; err != nil {
			return err
		}
		changed = true
		// Nodes persist their own last healthy snapshot. Only the current automatically
		// assembled payload needs to be retained by the control plane.
		return tx.Where("is_active = ? AND created_by = ?", false, edgeSnapshotAuthor).Delete(&ConfigVersionRow{}).Error
	})
	return changed && err == nil, err
}
