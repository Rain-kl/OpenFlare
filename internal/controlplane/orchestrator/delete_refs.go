// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package orchestrator

import (
	"context"
	"errors"

	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

var (
	// ErrTunnelInUse reports that a tunnel cannot be deleted while referenced by proxy routes.
	ErrTunnelInUse = errors.New("tunnel is referenced by proxy routes")
	// ErrCertificateReferenced reports that a TLS certificate is still bound to one or more site domains.
	ErrCertificateReferenced = errors.New("certificate is referenced by zone domains")
)

// DeleteTunnel verifies that id exists and is unbound by any proxy route before deleting the tunnel atomically.
func DeleteTunnel(ctx context.Context, id uint) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if _, err := cptunnel.GetTunnelByID(txCtx, id); err != nil {
			return err
		}
		boundCount, err := cpsite.CountRoutesByTunnelID(txCtx, id)
		if err != nil {
			return err
		}
		if boundCount > 0 {
			return ErrTunnelInUse
		}
		return cptunnel.DeleteTunnel(txCtx, id)
	})
}

// DeleteTLSCertificate verifies that no site domain references id before deleting the TLS certificate atomically.
func DeleteTLSCertificate(ctx context.Context, id uint) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		count, err := cpsite.CountZoneDomainsByCertificateID(txCtx, id)
		if err != nil {
			return err
		}
		if count > 0 {
			return ErrCertificateReferenced
		}
		if _, err := cpcert.GetCertificateByID(txCtx, id); err != nil {
			return err
		}
		return cpcert.DeleteCertificate(txCtx, id)
	})
}
