// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"encoding/json"
	"net/netip"
	"testing"
	"time"

	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRiskIPGroup(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, _ *gorm.DB) {
		ctx := t.Context()
		group, err := cpsecurity.RiskIPGroup(ctx)
		require.NoError(t, err)
		require.True(t, group.Enabled)
		require.JSONEq(t, `{"score_threshold":70}`, group.AutoConfig)
		// Same-name user groups must retain their own IDs, types and entries.
		custom, err := CreateIPGroup(ctx, IPGroupInput{Name: group.Name, Type: "manual", Enabled: false, IPList: []string{"192.0.2.1"}})
		require.NoError(t, err)
		require.False(t, custom.Enabled)
		require.Empty(t, custom.BuiltinKey)
		require.NotEqual(t, group.ID, custom.ID)
		require.NoError(t, DeleteIPGroup(ctx, custom.ID))
		require.Error(t, DeleteIPGroup(ctx, group.ID))
		_, err = SyncIPGroup(ctx, group.ID)
		require.Error(t, err)

		now := time.Now().UTC().Truncate(time.Microsecond)
		due, err := cpsecurity.ListDueWAFIPGroups(ctx, now)
		require.NoError(t, err)
		require.Empty(t, due)
		require.NoError(t, ApplyIPRiskSnapshot(ctx, now, nil))
		read := func() *IPGroupView {
			view, getErr := GetIPGroup(ctx, group.ID)
			require.NoError(t, getErr)
			return view
		}
		require.Empty(t, read().IPList)
		require.Empty(t, read().LastSyncedAt)
		mock := func(score int) cpobs.IPAssessment {
			confidence := 0.9
			return cpobs.IPAssessment{Status: "scored", Score: &score, Confidence: &confidence, AssessedAt: &now, ModelVersion: "test"}
		}
		input := IPGroupInput{Type: group.Type, Name: group.Name, Enabled: true}
		for _, raw := range []string{`{}`, `{"score_threshold":null}`, `{"score_threshold":-1}`, `{"score_threshold":101}`, `{"score_threshold":0.5}`} {
			input.AutoConfig = json.RawMessage(raw)
			_, err = UpdateIPGroup(ctx, group.ID, input)
			require.Error(t, err)
		}
		scores := map[netip.Addr]cpobs.IPAssessment{
			netip.MustParseAddr("192.0.2.1"):        mock(70),
			netip.MustParseAddr("::ffff:192.0.2.1"): mock(86),
			netip.MustParseAddr("192.0.2.2"):        mock(69),
			netip.MustParseAddr("192.0.2.3"):        {Status: "pending"},
			netip.MustParseAddr("192.0.2.4"):        mock(101),
			netip.MustParseAddr("192.0.2.5"):        mock(0),
			netip.MustParseAddr("2001:db8::1"):      mock(71),
		}
		require.NoError(t, ApplyIPRiskSnapshot(ctx, now, scores))
		got := read()
		require.Equal(t, []string{"2001:db8::1"}, got.IPList)
		require.Equal(t, 71, *got.ExtIPs[0].Score)
		require.Equal(t, 0.9, *got.ExtIPs[0].Confidence)
		require.Zero(t, got.ReferencedByRuleCount)
		tags, err := cpsecurity.IPGroupTags(ctx, []string{"2001:db8::1", "192.0.2.2"})
		require.NoError(t, err)
		require.Equal(t, []cpsecurity.IPGroupTag{{ID: group.ID, Name: group.Name}}, tags[0])
		require.Empty(t, tags[1])
		require.NoError(t, ApplyIPRiskSnapshot(ctx, now.Add(-time.Minute), map[netip.Addr]cpobs.IPAssessment{}))
		require.Equal(t, got.IPList, read().IPList)
		// An unchanged policy read before the batch must not write back its old members.
		require.NoError(t, cpsecurity.UpdateWAFIPGroup(ctx, group))
		require.Equal(t, got.IPList, read().IPList)
		input.AutoConfig = json.RawMessage(`{"score_threshold":0}`)
		input.IPList = []string{"192.0.2.1"}
		_, err = UpdateIPGroup(ctx, group.ID, input)
		require.Error(t, err)
		input.IPList = nil
		updated, err := UpdateIPGroup(ctx, group.ID, input)
		require.NoError(t, err)
		require.Empty(t, updated.IPList)
		require.NoError(t, ApplyIPRiskSnapshot(ctx, now.Add(time.Second), scores))
		require.Equal(t, []string{"192.0.2.1", "192.0.2.2", "2001:db8::1"}, read().IPList)
		input.Enabled = false
		_, err = UpdateIPGroup(ctx, group.ID, input)
		require.NoError(t, err)
		require.NoError(t, ApplyIPRiskSnapshot(ctx, now.Add(time.Minute), scores))
		require.Empty(t, read().IPList)
	})
}
