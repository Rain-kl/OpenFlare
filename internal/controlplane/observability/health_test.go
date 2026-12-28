// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDeleteResolvedHealthEventsBefore(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		now := time.Now().UTC().Truncate(time.Second)
		cutoff := now.AddDate(0, 0, -7)
		oldTime := cutoff.Add(-time.Hour)
		recentTime := cutoff.Add(time.Hour)

		events := []model.OpenFlareHealthEvent{
			{
				NodeID: "n1", EventType: "old_resolved", Severity: "warning", Status: "resolved",
				FirstTriggeredAt: oldTime, LastTriggeredAt: oldTime, ReportedAt: oldTime, ResolvedAt: &oldTime,
			},
			{
				NodeID: "n1", EventType: "old_resolved_null_at", Severity: "warning", Status: "resolved",
				FirstTriggeredAt: oldTime, LastTriggeredAt: oldTime, ReportedAt: oldTime, ResolvedAt: nil,
			},
			{
				NodeID: "n1", EventType: "recent_resolved", Severity: "warning", Status: "resolved",
				FirstTriggeredAt: recentTime, LastTriggeredAt: recentTime, ReportedAt: recentTime, ResolvedAt: &recentTime,
			},
			{
				NodeID: "n1", EventType: "old_active", Severity: "critical", Status: "active",
				FirstTriggeredAt: oldTime, LastTriggeredAt: oldTime, ReportedAt: oldTime,
			},
		}
		require.NoError(t, conn.Create(&events).Error)

		deleted, err := DeleteResolvedHealthEventsBefore(ctx, cutoff)
		require.NoError(t, err)
		require.EqualValues(t, 2, deleted)

		var remaining []string
		require.NoError(t, conn.Model(&model.OpenFlareHealthEvent{}).Order("event_type asc").Pluck("event_type", &remaining).Error)
		require.Equal(t, []string{"old_active", "recent_resolved"}, remaining)
	})
}
