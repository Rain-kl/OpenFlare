// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const snapshotPollInterval = 2 * time.Second

var refreshRequested = make(chan struct{}, 1)

// RequestRefresh wakes the snapshot compiler after a committed write.
func RequestRefresh() {
	select {
	case refreshRequested <- struct{}{}:
	default:
	}
}

// StartRefreshLoop assembles changes immediately after API writes and polls for
// committed writes from workers and other controller instances.
func StartRefreshLoop(ctx context.Context) lifecycle.ShutdownFunc {
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(snapshotPollInterval)
		defer ticker.Stop()
		var lastError string
		for {
			err := RefreshSiteSnapshot(loopCtx)
			if err == nil {
				lastError = ""
			} else if loopCtx.Err() == nil && err.Error() != lastError {
				lastError = err.Error()
				logger.ErrorF(loopCtx, "refresh live edge snapshot: %v", err)
			}
			select {
			case <-loopCtx.Done():
				return
			case <-refreshRequested:
			case <-ticker.C:
			}
		}
	}()
	return func(ctx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// RefreshSiteSnapshot compiles committed configuration changes and notifies nodes.
func RefreshSiteSnapshot(ctx context.Context) error {
	ctx = db.WithPrimaryReads(ctx)
	sourceRevision, compiledRevision, err := SiteRevisions(ctx)
	if err != nil || sourceRevision == compiledRevision {
		return err
	}
	var bundle *configBundle
	err = db.WithinReadSnapshot(ctx, func(txCtx context.Context) error {
		var err error
		bundle, err = buildCurrentConfigBundle(txCtx)
		return err
	})
	if err != nil {
		return err
	}
	changed, err := CommitSiteSnapshot(ctx, sourceRevision, bundle.SnapshotJSON, bundle.SupportFilesJSON, bundle.Checksum)
	if changed {
		listener.EmitAgentConfigChanged(ctx, listener.AgentConfigChanged{})
	}
	return err
}
