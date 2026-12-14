// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"encoding/json"
	"testing"
	"time"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRiskIPGroup(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		group, err := cpsecurity.RiskIPGroup(ctx)
		require.NoError(t, err)
		require.True(t, group.Enabled)
		require.Equal(t, 5, group.SyncIntervalMinutes)
		require.JSONEq(t, `{"score_threshold":70}`, group.AutoConfig)

		// Same-name user groups must retain their own IDs, types and entries.
		custom, err := CreateIPGroup(ctx, IPGroupInput{Name: group.Name, Type: "manual", Enabled: false, IPList: []string{"192.0.2.1"}})
		require.NoError(t, err)
		require.False(t, custom.Enabled)
		require.Empty(t, custom.BuiltinKey)
		require.NotEqual(t, group.ID, custom.ID)
		require.NoError(t, DeleteIPGroup(ctx, custom.ID))
		require.Error(t, DeleteIPGroup(ctx, group.ID))

		read := func() *IPGroupView {
			view, getErr := GetIPGroup(ctx, group.ID)
			require.NoError(t, getErr)
			return view
		}
		readModel := func() *cpsecurity.WAFIPGroup {
			model, getErr := cpsecurity.RiskIPGroup(ctx)
			require.NoError(t, getErr)
			return model
		}

		base := time.Now().UTC().Truncate(time.Microsecond).Add(-10 * time.Minute)
		due, err := cpsecurity.ListDueWAFIPGroups(ctx, base)
		require.NoError(t, err)
		require.Len(t, due, 1)
		require.Equal(t, group.ID, due[0].ID)

		// Empty assessment table syncs cleanly and clears the immediate due state.
		emptyRes, err := syncOpenFlareWAFIPGroup(ctx, readModel(), base)
		require.NoError(t, err)
		require.Equal(t, ipGroupSyncSuccess, emptyRes.Status)
		require.Empty(t, emptyRes.Group.IPList)
		require.NotEmpty(t, emptyRes.SyncedAt)
		require.NotEmpty(t, emptyRes.NextSyncAt)
		due, err = cpsecurity.ListDueWAFIPGroups(ctx, base.Add(time.Minute))
		require.NoError(t, err)
		require.Empty(t, due)

		insertAssessment := func(ip string, at time.Time, observed, eligible, episodes, scanScore, legacyHits int, unattributed *int, truncated bool) {
			err := conn.Exec(
				`INSERT INTO of_ip_assessments
				(remote_addr, assessed_us, observed, eligible, episodes, last_hit_us, model_version, scan_hits, legacy_hits, series_hits, scan_score, unattributed_hits, window_truncated)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ip, at.UnixMicro(), observed, eligible, episodes, at.UnixMicro(), "behavior-episodes/v5", 1, legacyHits, 0, scanScore, unattributed, truncated,
			).Error
			require.NoError(t, err)
		}

		t1 := base.Add(2 * time.Minute)
		unattributed := 1
		// Qualified public profiles above threshold 70 (decoupled from unattributed/window_truncated gates).
		insertAssessment("198.51.100.10", t1.Add(-time.Minute), 100, 100, 1, 87, 0, &unattributed, false)
		insertAssessment("198.51.100.11", t1.Add(-time.Minute), 100, 80, 71, 0, 0, nil, true)
		insertAssessment("::ffff:198.51.100.7", t1.Add(-time.Minute), 10, 9, 88, 0, 0, nil, false)
		insertAssessment("2001:db8::1", t1.Add(-time.Minute), 10, 10, 75, 0, 0, nil, false)
		// Boundary and excluded profiles.
		insertAssessment("198.51.100.12", t1.Add(-time.Minute), 10, 10, 70, 0, 0, nil, false)     // score == threshold
		insertAssessment("198.51.100.13", t1.Add(-time.Minute), 10, 10, 69, 0, 0, nil, false)     // score < threshold
		insertAssessment("198.51.100.14", t1.Add(-time.Minute), 10, 0, 90, 0, 0, nil, false)      // insufficient
		insertAssessment("198.51.100.15", t1.Add(-2*time.Minute), 10, 10, 90, 0, 0, nil, false)   // superseded high
		insertAssessment("198.51.100.15", t1.Add(-time.Minute), 10, 10, 20, 0, 0, nil, false)     // latest low
		insertAssessment("198.51.100.16", t1.Add(-2*time.Minute), 10, 10, 20, 0, 0, nil, false)   // superseded low
		insertAssessment("198.51.100.16", t1.Add(-time.Minute), 10, 10, 85, 0, 0, nil, false)     // latest high
		insertAssessment("198.51.100.17", t1.Add(-31*24*time.Hour), 10, 10, 95, 0, 0, nil, false) // expired > 30d
		insertAssessment("192.168.1.10", t1.Add(-time.Minute), 10, 10, 95, 0, 0, nil, false)      // private IPv4
		insertAssessment("127.0.0.1", t1.Add(-time.Minute), 10, 10, 95, 0, 0, nil, false)         // loopback

		res1, err := syncOpenFlareWAFIPGroup(ctx, readModel(), t1)
		require.NoError(t, err)
		want1 := []string{"198.51.100.10", "198.51.100.11", "198.51.100.16", "198.51.100.7", "2001:db8::1"}
		require.Equal(t, want1, res1.Group.IPList)
		require.Equal(t, len(want1), res1.IPCount)
		require.Equal(t, ipGroupSyncSuccess, res1.Status)
		require.Equal(t, 87, *res1.Group.ExtIPs[0].Score)
		require.Equal(t, 1.0, *res1.Group.ExtIPs[0].Confidence)
		require.Equal(t, 71, *res1.Group.ExtIPs[1].Score)
		require.InDelta(t, 0.8, *res1.Group.ExtIPs[1].Confidence, 1e-9)

		tags, err := cpsecurity.IPGroupTags(ctx, []string{"198.51.100.10", "198.51.100.12"})
		require.NoError(t, err)
		require.Equal(t, []cpsecurity.IPGroupTag{{ID: group.ID, Name: group.Name}}, tags[0])
		require.Empty(t, tags[1])

		// Full replacement ("delete old then insert new") on next sync.
		t2 := t1.Add(2 * time.Minute)
		insertAssessment("198.51.100.11", t2, 10, 10, 10, 0, 0, nil, false)
		insertAssessment("203.0.113.50", t2, 10, 10, 92, 0, 0, nil, false)
		res2, err := syncOpenFlareWAFIPGroup(ctx, readModel(), t2)
		require.NoError(t, err)
		want2 := []string{"198.51.100.10", "198.51.100.16", "198.51.100.7", "2001:db8::1", "203.0.113.50"}
		require.Equal(t, want2, res2.Group.IPList)

		// Validation rejects invalid thresholds.
		input := IPGroupInput{Type: group.Type, Name: group.Name, Enabled: true}
		for _, raw := range []string{`{}`, `{"score_threshold":null}`, `{"score_threshold":-1}`, `{"score_threshold":101}`, `{"score_threshold":0.5}`} {
			input.AutoConfig = json.RawMessage(raw)
			_, err = UpdateIPGroup(ctx, group.ID, input)
			require.Error(t, err)
		}

		// Schedule-only update preserves members and makes the group due again.
		input.AutoConfig = json.RawMessage(`{"score_threshold":70}`)
		input.SyncIntervalMinutes = 15
		schedUpdated, err := UpdateIPGroup(ctx, group.ID, input)
		require.NoError(t, err)
		require.Equal(t, 15, schedUpdated.SyncIntervalMinutes)
		require.Equal(t, want2, schedUpdated.IPList)
		require.Empty(t, schedUpdated.NextSyncAt)
		due, err = cpsecurity.ListDueWAFIPGroups(ctx, t2.Add(time.Second))
		require.NoError(t, err)
		require.Len(t, due, 1)

		// Unchanged save preserves members and timestamps.
		unchanged, err := UpdateIPGroup(ctx, group.ID, input)
		require.NoError(t, err)
		require.Equal(t, want2, unchanged.IPList)

		// Threshold update clears stale members, then SyncDueWAFIPGroups repopulates with the new threshold.
		input.AutoConfig = json.RawMessage(`{"score_threshold":0}`)
		input.IPList = []string{"192.0.2.1"}
		_, err = UpdateIPGroup(ctx, group.ID, input)
		require.Error(t, err)
		input.IPList = nil
		updated, err := UpdateIPGroup(ctx, group.ID, input)
		require.NoError(t, err)
		require.Empty(t, updated.IPList)
		require.Empty(t, updated.LastSyncedAt)
		require.Empty(t, updated.NextSyncAt)

		require.NoError(t, SyncDueWAFIPGroups(ctx))
		repopulated := read()
		wantAbove0 := []string{
			"198.51.100.10", "198.51.100.11", "198.51.100.12", "198.51.100.13",
			"198.51.100.15", "198.51.100.16", "198.51.100.7", "2001:db8::1", "203.0.113.50",
		}
		require.Equal(t, wantAbove0, repopulated.IPList)
		require.Equal(t, ipGroupSyncSuccess, repopulated.LastSyncStatus)

		// Disabling clears members, skips due polling, and rejects manual sync.
		input.Enabled = false
		_, err = UpdateIPGroup(ctx, group.ID, input)
		require.NoError(t, err)
		disabled := read()
		require.Empty(t, disabled.IPList)
		due, err = cpsecurity.ListDueWAFIPGroups(ctx, time.Now().UTC().Add(time.Hour))
		require.NoError(t, err)
		require.Empty(t, due)
		_, err = SyncIPGroup(ctx, group.ID)
		require.Error(t, err)
	})
}
