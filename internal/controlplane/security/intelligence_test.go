// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntelligenceBackfill(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		st, err := logstore.Active(ctx)
		require.NoError(t, err)
		tables, err := st.AccessLogs.IntelligenceTables(ctx)
		require.NoError(t, err)
		require.Len(t, tables, 4)
		base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		require.NoError(t, st.AccessLogs.EnsurePartitions(ctx, base, time.Now()))
		ip := netip.MustParseAddr("192.0.2.9")
		hit := func(id uint64, minute int) m.NodeAccessLog {
			at := base.Add(time.Duration(minute) * time.Minute)
			rule := uint32(9)
			return m.NodeAccessLog{ID: id, NodeID: "edge", LoggedAt: at, StartedAtUnixUs: at.UnixMicro(), RemoteAddr: ip.String(), PeerAddr: ip.String(), ClientIPSource: "peer", SiteRouteID: 5, SiteReleaseSequence: 2, SitePayloadChecksum: strings.Repeat("a", 64), Host: "test.example", RequestID: fmt.Sprintf("%032x", id), WAFAction: "blocked", DetectionCount: 1, SecurityEvents: []m.RequestSecurityEvent{{EventID: fmt.Sprintf("%032x", id+1000), RuleID: &rule, RuleLevel: "enabled", Reason: "attack_protection"}}}
		}
		ordinary := hit(3, 0)
		ordinary.RemoteAddr = "192.0.2.10"
		ordinary.WAFAction = "observed"
		ordinary.StatusCode = 429
		legacy := m.NodeAccessLog{ID: 4, NodeID: "edge", LoggedAt: base, RemoteAddr: "192.0.2.11"}
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{hit(1, 0), hit(2, 8), ordinary, legacy}))
		before := time.Now()
		step := func(more bool) {
			t.Helper()
			got, _, err := AnalyzeNextPage(ctx)
			require.NoError(t, err)
			require.Equal(t, more, got)
		}
		step(true)
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyIntelligenceEngineEnabled, "false"))
		step(false)
		p, err := ReadProgress(ctx)
		require.NoError(t, err)
		require.Zero(t, p.Processed)
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyIntelligenceEngineEnabled, "true"))
		step(false)
		step(false)
		asOf := time.Now()
		read := func(at time.Time) map[netip.Addr]Review {
			v, err := ReadReviews(ctx, []netip.Addr{ip, ip.Next(), ip.Next().Next()}, at)
			require.NoError(t, err)
			return v
		}
		require.Empty(t, read(before))
		v := read(asOf)
		require.Len(t, v, 3)
		require.Equal(t, 2, v[ip].Score)
		require.Equal(t, 1, v[ip.Next()].Eligible)
		require.Zero(t, v[ip.Next()].Score)
		require.Zero(t, v[ip.Next().Next()].Eligible)
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, []m.NodeAccessLog{hit(5, 4)}))
		step(true)
		step(false)
		require.Equal(t, 1, read(time.Now())[ip].Score)
		require.Equal(t, 2, read(asOf)[ip].Score)
		p, err = ReadProgress(ctx)
		require.NoError(t, err)
		require.Len(t, p.Findings, 1)
		require.Equal(t, 1, p.Findings[0].Episodes)
	})
}

type busySourceStore struct {
	logstore.AccessLogStore
	calls int
}

func (s *busySourceStore) AssessmentRequests(_ context.Context, ips []string, _ uint64, _ time.Time, single bool) ([]m.NodeAccessLog, error) {
	s.calls++
	if !single {
		return nil, logstore.ErrAssessmentPageFull
	}
	return []m.NodeAccessLog{{RemoteAddr: ips[0], LoggedAt: time.Now()}}, nil
}

func TestBusySourceCommitsOnlyConsumedPrefix(t *testing.T) {
	logs := new(busySourceStore)
	ips := []string{"192.0.2.1", "192.0.2.2", "192.0.2.3", "192.0.2.4"}
	for len(ips) > 0 {
		rows, n, err := assessSources(t.Context(), logs, ips, 4, time.Now().Add(-time.Hour))
		require.NoError(t, err)
		require.Equal(t, 1, n)
		require.Len(t, rows, 1)
		require.Equal(t, ips[0], rows[0].RemoteAddr)
		ips = ips[n:]
	}
	require.Equal(t, 8, logs.calls)
}
