// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	"context"
	"fmt"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
)

const (
	computePackageCleanupGrace = time.Minute
	computePackageCleanupBatch = 100
)

// CleanupObsoletePackages detaches drained deployment uploads and removes unreferenced reserved objects.
func CleanupObsoletePackages(ctx context.Context, now time.Time) error {
	cutoff := now.Add(-computePackageCleanupGrace)
	var after uint
	retired := 0
	for {
		items, err := ListObsoletePackages(ctx, now, cutoff, after, computePackageCleanupBatch)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			if retired > 0 {
				task.AppendLog(ctx, "Retired %d Compute package references", retired)
			}
			return nil
		}
		for _, item := range items {
			uploadID, _, err := RetireObsoletePackage(ctx, item.ProjectID, item.DeploymentID, now, cutoff)
			if err != nil {
				return fmt.Errorf("retire Compute package %d: %w", item.DeploymentID, err)
			}
			if uploadID != 0 {
				retired++
				upload.InvalidateUploadMetaCache(ctx, uploadID)
			}
		}
		after = items[len(items)-1].DeploymentID
	}
}
