//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tasks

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

func TestTemporalEvidenceTransfer(t *testing.T) {
	testdb.OpenMigratedClickHouse(t)
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		sql, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		ch, err := logstore.BuildForMigration(ctx, "clickhouse")
		require.NoError(t, err)
		_, err = ch.AccessLogs.DeleteAll(ctx)
		require.NoError(t, err)
		now := time.Now().UTC().Truncate(time.Microsecond)
		rows := make([]m.TemporalEvidence, 257)
		for i := range rows {
			rows[i] = m.TemporalEvidence{
				EvidenceID: fmt.Sprintf("%064x", len(rows)-i), LoggedAt: now, StartedAtUnixUs: now.Add(-time.Second).UnixMicro(), AvailableAtUnixUs: now.Add(5 * time.Second).UnixMicro(),
				SiteRouteID: 123, Host: "demo.example", RemoteAddr: "192.0.2.5", NodeID: "n1", Scenario: "openflare/repeated-429", ScenarioVersion: "1.0", EventCount: 12,
				RequestIDs: strings.Repeat("b", 32) + "," + fmt.Sprintf("%032x", i+1),
			}
		}
		require.NoError(t, sql.AccessLogs.BatchInsertTemporal(ctx, rows))
		require.NoError(t, copyTemporal(ctx, sql, ch))
		_, err = sql.AccessLogs.DeleteAll(ctx)
		require.NoError(t, err)
		require.NoError(t, copyTemporal(ctx, ch, sql))
		got, err := sql.AccessLogs.TemporalEvidence(ctx, m.TemporalQuery{Limit: 300})
		require.NoError(t, err)
		require.Equal(t, rows, got)
	})
}
