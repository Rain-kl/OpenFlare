// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// VerifiedAttachmentProof is a relay-reported liveness proof for an active connector tunnel.
type VerifiedAttachmentProof = store.VerifiedAttachmentProof

// ListTunnels returns all logical tunnels ordered newest first.
func ListTunnels(ctx context.Context) ([]model.Tunnel, error) {
	return store.ListTunnels(ctx)
}

// GetTunnelByID loads one tunnel by primary key.
func GetTunnelByID(ctx context.Context, id uint) (*model.Tunnel, error) {
	return store.GetTunnelByID(ctx, id)
}

// GetTunnelByAccessToken loads one tunnel by access token.
func GetTunnelByAccessToken(ctx context.Context, token string) (*model.Tunnel, error) {
	return store.GetTunnelByAccessToken(ctx, token)
}

// CreateTunnel inserts a new logical tunnel while locking its referenced owner region.
func CreateTunnel(ctx context.Context, tunnel *model.Tunnel) error {
	return store.CreateTunnel(ctx, tunnel)
}

// UpdateTunnelFields updates selected tunnel fields while locking any referenced owner region.
func UpdateTunnelFields(ctx context.Context, tunnel *model.Tunnel, fields ...string) error {
	return store.UpdateTunnelFields(ctx, tunnel, fields...)
}

// UpdateTunnelColumns applies partial column updates on a tunnel.
func UpdateTunnelColumns(ctx context.Context, tunnel *model.Tunnel, changes map[string]any) error {
	return store.UpdateTunnelColumns(ctx, tunnel, changes)
}

// DeleteTunnel deletes a tunnel alongside its connectors, attachments, and L4 services atomically.
func DeleteTunnel(ctx context.Context, id uint) error {
	return store.DeleteTunnel(ctx, id)
}

// ListTunnelConnectors returns tunnel connectors optionally filtered by tunnelID.
func ListTunnelConnectors(ctx context.Context, tunnelID uint) ([]model.TunnelConnector, error) {
	return store.ListTunnelConnectors(ctx, tunnelID)
}

// GetTunnelConnectorByConnectorID loads one connector by its string connector_id.
func GetTunnelConnectorByConnectorID(ctx context.Context, connectorID string) (*model.TunnelConnector, error) {
	return store.GetTunnelConnectorByConnectorID(ctx, connectorID)
}

// UpsertTunnelConnector inserts or updates a non-revoked connector belonging to the tunnel.
func UpsertTunnelConnector(ctx context.Context, connector *model.TunnelConnector, heartbeat bool) error {
	return store.UpsertTunnelConnector(ctx, connector, heartbeat)
}

// UpdateTunnelConnectorColumns updates specific columns of a connector by ID.
func UpdateTunnelConnectorColumns(ctx context.Context, id uint, changes map[string]any) error {
	return store.UpdateTunnelConnectorColumns(ctx, id, changes)
}

// CountActiveTunnelConnectors counts non-revoked connectors seen on or after minSeenAt.
func CountActiveTunnelConnectors(ctx context.Context, tunnelID uint, minSeenAt time.Time, excludeConnectorID string) (int64, error) {
	return store.CountActiveTunnelConnectors(ctx, tunnelID, minSeenAt, excludeConnectorID)
}

// ListTunnelAttachments returns tunnel attachments filtered by optional tunnelID and connectorID.
func ListTunnelAttachments(ctx context.Context, tunnelID uint, connectorID string) ([]model.TunnelAttachment, error) {
	return store.ListTunnelAttachments(ctx, tunnelID, connectorID)
}

// ReconcileConnectorAttachments upserts negotiated attachments and drains deselected edges atomically.
func ReconcileConnectorAttachments(ctx context.Context, connectorID string, desired []model.TunnelAttachment) error {
	return store.ReconcileConnectorAttachments(ctx, connectorID, desired)
}

// ReconcileEdgeTunnelAttachments activates or stales lease-scoped attachments for edgeID.
func ReconcileEdgeTunnelAttachments(ctx context.Context, edgeID uint, proofs []VerifiedAttachmentProof, now time.Time) (bool, error) {
	return store.ReconcileEdgeTunnelAttachments(ctx, edgeID, proofs, now)
}

// DeleteTunnelAttachmentsByConnector removes all attachments recorded for connectorID.
func DeleteTunnelAttachmentsByConnector(ctx context.Context, connectorID string) error {
	return store.DeleteTunnelAttachmentsByConnector(ctx, connectorID)
}

// ListTunnelServices returns L4 tunnel services optionally filtered by tunnelID.
func ListTunnelServices(ctx context.Context, tunnelID uint) ([]model.TunnelService, error) {
	return store.ListTunnelServices(ctx, tunnelID)
}

// GetTunnelServiceByID loads a single tunnel L4 service by ID.
func GetTunnelServiceByID(ctx context.Context, id uint) (*model.TunnelService, error) {
	return store.GetTunnelServiceByID(ctx, id)
}

// CreateTunnelService inserts a new tunnel L4 service.
func CreateTunnelService(ctx context.Context, service *model.TunnelService) error {
	return store.CreateTunnelService(ctx, service)
}

// UpdateTunnelServiceFields updates selected fields of an L4 tunnel service.
func UpdateTunnelServiceFields(ctx context.Context, service *model.TunnelService, fields ...string) error {
	return store.UpdateTunnelServiceFields(ctx, service, fields...)
}

// DeleteTunnelService deletes an L4 tunnel service by ID.
func DeleteTunnelService(ctx context.Context, id uint) error {
	return store.DeleteTunnelService(ctx, id)
}
