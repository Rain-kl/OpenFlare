// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package store isolates Tunnel routing and revision persistence.
package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// IncrementConfigRevision bumps the per-tunnel revision without changing its structural timestamp.
func IncrementConfigRevision(ctx context.Context, tunnelID uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(&model.Tunnel{}).Where("id = ?", tunnelID).
		UpdateColumn("config_revision", gorm.Expr("config_revision + 1")).Error
}

// Route is the owner-scoped tunnel projection used to produce Edge routes.
type Route struct {
	ID            uint
	TunnelID      string
	RegionID      *uint
	QuarantinedAt *time.Time
	UpdatedAt     time.Time
}

// ListRoutes returns the owner's enabled tunnels in stable publication order.
func ListRoutes(ctx context.Context, ownerID uint64) ([]Route, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []Route
	err := conn.Model(&model.Tunnel{}).Select("id", "tunnel_id", "region_id", "quarantined_at", "updated_at").
		Where("owner_user_id = ? AND enabled = ?", ownerID, true).Order("id").Find(&rows).Error
	return rows, err
}

// VerifiedAttachment contains only the information required to rank a usable Edge attachment.
type VerifiedAttachment struct {
	TunnelID       uint
	EdgeNodeID     uint
	LeaseExpiresAt time.Time
	PrimaryLink    bool
	RTTMs          int `gorm:"column:rtt_ms"`
}

// ListVerifiedAttachments loads verified active and draining grants for an owner.
func ListVerifiedAttachments(ctx context.Context, ownerID uint64, now time.Time) ([]VerifiedAttachment, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []VerifiedAttachment
	err := conn.Table("of_tunnel_attachments AS a").
		Select("a.tunnel_id, a.edge_node_id, a.lease_expires_at, a.primary_link, a.rtt_ms").
		Joins("JOIN of_tunnels AS t ON t.id = a.tunnel_id").
		Where("t.owner_user_id = ? AND t.enabled = ? AND t.region_id IS NOT NULL", ownerID, true).
		Where("a.state IN ? AND a.relay_verified_at IS NOT NULL AND a.lease_expires_at > ?",
			[]string{model.TunnelAttachmentStateActive, model.TunnelAttachmentStateDraining}, now).
		Scan(&rows).Error
	return rows, err
}
