// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"time"
)

// ConfigVersionRow stores an internal Edge configuration snapshot.
type ConfigVersionRow struct {
	Version          string    `gorm:"primaryKey;size:32;not null"`
	SourceVersion    string    `gorm:"size:32;not null;default:'';index"`
	SnapshotJSON     string    `gorm:"type:text;not null"`
	MainConfig       string    `gorm:"type:text;not null;default:''"`
	RenderedConfig   string    `gorm:"type:text;not null"`
	SupportFilesJSON string    `gorm:"type:text;not null;default:'[]'"`
	Checksum         string    `gorm:"size:64;not null"`
	IsActive         bool      `gorm:"not null;default:false;index"`
	Engine           string    `gorm:"size:32;not null;default:'pingora';index:idx_of_config_versions_engine_active"`
	ReleaseSequence  int64     `gorm:"not null;default:0"`
	PayloadChecksum  string    `gorm:"size:64;not null;default:''"`
	CreatedBy        string    `gorm:"size:64;not null"`
	CreatedAt        time.Time `gorm:"autoCreateTime"`
}

// TableName returns the GORM table name.
func (*ConfigVersionRow) TableName() string {
	return "of_config_versions"
}

// SnapshotState tracks committed changes to the source and their compilation.
type SnapshotState struct {
	ID               int   `gorm:"primaryKey;autoIncrement:false"`
	SourceRevision   int64 `gorm:"not null;default:0"`
	CompiledRevision int64 `gorm:"not null;default:0"`
}

// TableName returns the singleton state table.
func (SnapshotState) TableName() string { return "of_edge_snapshot_state" }
