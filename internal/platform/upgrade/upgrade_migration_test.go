// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upgrade

import (
	"context"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMigratedDatabaseEndToEndUpgradeWorkflow(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, database *gorm.DB) {
		ctx := context.Background()

		// Baseline seeded by Goose migration must already be applied and confirmed on fresh install.
		var baseline model.AppVersion
		require.NoError(t, database.Where("version = ?", "4.3.5").First(&baseline).Error)
		assert.True(t, baseline.IsApplied)
		assert.True(t, baseline.IsConfirmed)

		pendingBefore, err := ListPendingNotices(ctx, 1, true)
		require.NoError(t, err)
		assert.Empty(t, pendingBefore.Notices)

		// Simulate subsequent version migrations inserted by Goose (4.4.0, 4.5.0).
		require.NoError(t, database.Create(&model.AppVersion{
			Version:     "4.4.0",
			Title:       "OpenFlare 4.4.0",
			Summary:     "Upgrade step 1",
			NoticeKind:  model.AppVersionNoticeUpgrade,
			NoticeScope: model.AppVersionScopeAdmin,
		}).Error)
		require.NoError(t, database.Create(&model.AppVersion{
			Version:     "4.5.0",
			Title:       "OpenFlare 4.5.0",
			Summary:     "Upgrade step 2",
			NoticeKind:  model.AppVersionNoticeUpgrade,
			NoticeScope: model.AppVersionScopeAdmin,
		}).Error)

		reg := NewRegistry()
		var order []string
		require.NoError(t, reg.Register(Step{
			Version: "4.4.0",
			Run: func(context.Context) error {
				order = append(order, "4.4.0")
				return nil
			},
		}))
		require.NoError(t, reg.Register(Step{
			Version: "4.5.0",
			Run: func(context.Context) error {
				order = append(order, "4.5.0")
				return nil
			},
		}))

		report, err := Reconcile(ctx, Options{
			BuildVersion: "v4.5.0",
			Registry:     reg,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"4.4.0", "4.5.0"}, order)
		assert.Equal(t, []string{"4.4.0", "4.5.0"}, report.AppliedVersions)

		pendingAfter, err := ListPendingNotices(ctx, 1, true)
		require.NoError(t, err)
		assert.Equal(t, "4.3.5", pendingAfter.FromVersion)
		assert.Equal(t, "4.5.0", pendingAfter.CurrentVersion)
		require.Len(t, pendingAfter.Notices, 2)

		require.NoError(t, ConfirmNotices(ctx, 1, true, ConfirmNoticesRequest{
			Versions: []string{"4.4.0", "4.5.0"},
			Accepted: true,
		}))

		pendingConfirmed, err := ListPendingNotices(ctx, 1, true)
		require.NoError(t, err)
		assert.Empty(t, pendingConfirmed.Notices)
	})
}
