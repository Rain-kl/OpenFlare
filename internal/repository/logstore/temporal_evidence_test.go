// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTemporalEvidence(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		st, err := logstore.BuildForMigration(t.Context(), dialect)
		require.NoError(t, err)
		checkEvidence(t, st.AccessLogs)
	})
}

func checkEvidence(t *testing.T, st logstore.AccessLogStore) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	base := m.TemporalEvidence{
		LoggedAt: now, StartedAtUnixUs: now.Add(-time.Second).UnixMicro(), AvailableAtUnixUs: now.Add(15 * time.Second).UnixMicro(),
		SiteRouteID: 123, Host: "demo.example", RemoteAddr: "2001:db8::10", NodeID: "n1", Scenario: "openflare/repeated-429", ScenarioVersion: "1.0", EventCount: 12,
		RequestIDs: strings.Repeat("a", 32) + "," + strings.Repeat("b", 32),
	}
	rows := []m.TemporalEvidence{base, base, base}
	for i := range rows {
		rows[i].EvidenceID = fmt.Sprintf("%064x", i+1)
	}
	rows[2].SiteRouteID = 321
	rows[2].NodeID = "n2"
	require.NoError(t, st.BatchInsertTemporal(ctx, rows))
	retry := append([]m.TemporalEvidence(nil), rows...)
	for i := range retry {
		retry[i].AvailableAtUnixUs++
	}
	require.NoError(t, st.BatchInsertTemporal(ctx, retry))
	lo, hi, err := st.TemporalRange(ctx)
	require.NoError(t, err)
	require.True(t, lo.Equal(now) && hi.Equal(now))
	q := m.TemporalQuery{RemoteAddr: base.RemoteAddr, Since: now, Until: now.Add(time.Microsecond), AsOf: now, Limit: 1}
	check := func(want ...m.TemporalEvidence) {
		t.Helper()
		got, err := st.TemporalEvidence(ctx, q)
		require.NoError(t, err)
		require.Len(t, got, len(want))
		for i := range got {
			require.Equal(t, want[i], got[i])
		}
	}
	check()
	q.AsOf = now.Add(time.Minute)
	check(rows[2])
	q.Before = now
	q.BeforeID = rows[2].EvidenceID
	check(rows[1])
	q.BeforeID = rows[1].EvidenceID
	check(rows[0])
	q.Before = time.Time{}
	q.Limit = 10
	q.SiteRouteID = 123
	q.RequestID = strings.Repeat("b", 32)
	check(rows[1], rows[0])
	q.RequestID = strings.Repeat("e", 32)
	check()
	q.RequestID = ""
	q.SiteRouteID = 0
	q.Until = now
	check()
	q.Until = now.Add(time.Second)
	check(rows[2], rows[1], rows[0])
	bad := rows[0]
	bad.RequestIDs = strings.Repeat("a", 32) + "," + strings.Repeat("a", 32)
	require.Error(t, st.BatchInsertTemporal(ctx, []m.TemporalEvidence{bad}))
	_, err = st.DeleteByNodeBefore(ctx, "n2", now.Add(time.Second))
	require.NoError(t, err)
	check(rows[1], rows[0])
	_, err = st.DeleteBefore(ctx, now.Add(time.Second))
	require.NoError(t, err)
	check()
	scan := rows[0]
	scan.SiteRouteID = 0
	scan.Scenario = "crowdsecurity/http-probing"
	scan.EvidenceID = strings.Repeat("c", 64)
	require.NoError(t, st.BatchInsertTemporal(ctx, []m.TemporalEvidence{scan}))
	check(scan)
	badHost := scan
	badHost.Host = ""
	badHost.EvidenceID = strings.Repeat("d", 64)
	require.Error(t, st.BatchInsertTemporal(ctx, []m.TemporalEvidence{badHost}))
}
