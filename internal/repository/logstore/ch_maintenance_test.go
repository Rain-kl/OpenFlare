// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package logstore

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTableTTLCutoff(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	got := tableTTLCutoff(30, now)
	assert.Equal(t, now.Add(-30*24*time.Hour), got)

	got = tableTTLCutoff(90, now)
	assert.Equal(t, now.Add(-90*24*time.Hour), got)

	// Invalid TTL floors to 1 day.
	got = tableTTLCutoff(0, now)
	assert.Equal(t, now.Add(-24*time.Hour), got)
}

func TestTableTTLDaysMatchDDL(t *testing.T) {
	sqlFiles, err := filepath.Glob(filepath.Join("..", "..", "infra", "persistence", "migrator", "goose", "clickhouse", "*.sql"))
	require.NoError(t, err)
	require.NotEmpty(t, sqlFiles)

	createTTLRe := regexp.MustCompile(`(?is)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-z0-9_]+)\b[\s\S]*?TTL\s+[^;]*?INTERVAL\s+(\d+)\s+DAY`)
	alterTTLRe := regexp.MustCompile(`(?is)ALTER\s+TABLE\s+([a-z0-9_]+)\s+MODIFY\s+TTL\s+[^;]*?INTERVAL\s+(\d+)\s+DAY`)

	ttlByTable := make(map[string]int)
	for _, path := range sqlFiles {
		data, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		text := string(data)
		for _, re := range []*regexp.Regexp{createTTLRe, alterTTLRe} {
			for _, m := range re.FindAllStringSubmatch(text, -1) {
				days, parseErr := strconv.Atoi(m[2])
				require.NoError(t, parseErr)
				ttlByTable[m[1]] = days
			}
		}
	}

	expected := map[string]int{
		analyticsmodel.NodeAccessLog{}.TableName():        chTableTTLDaysNodeAccessLogs,
		analyticsmodel.NodeMetricSnapshot{}.TableName():   chTableTTLDaysNodeMetricSnapshots,
		analyticsmodel.NodePingRecord{}.TableName():       chTableTTLDaysNodePingRecords,
		analyticsmodel.UserAccessLog{}.TableName():        chTableTTLDaysUserAccessLogs,
		analyticsmodel.NetworkQualitySample{}.TableName(): chTableTTLDaysNetworkQualitySamples,
		analyticsmodel.DNSMetricSnapshot{}.TableName():    chTableTTLDaysDNSMetricSnapshots,
	}
	for table, wantDays := range expected {
		gotDays, ok := ttlByTable[table]
		require.Truef(t, ok, "missing TTL definition in ClickHouse DDL for table %s", table)
		assert.Equalf(t, wantDays, gotDays, "TTL days mismatch for table %s", table)
	}
}

type chMaintenanceMockConn struct {
	chMockConn
	execs []string
}

func (m *chMaintenanceMockConn) QueryRow(_ context.Context, query string, args ...any) driver.Row {
	m.queries = append(m.queries, query)
	m.queryArgs = append(m.queryArgs, args)
	return chWildcardCountRow{}
}

func (m *chMaintenanceMockConn) Exec(_ context.Context, query string, _ ...any) error {
	m.execs = append(m.execs, query)
	return nil
}

func TestCHDeleteObservabilityTTLTargetsCorrectTableAndColumn(t *testing.T) {
	ResetForTest()
	SetConfigReader(func(_ context.Context, _ string) (string, error) { return "", nil })
	defer ResetForTest()

	mock := &chMaintenanceMockConn{}
	db.SetChConnForTest(mock)
	t.Cleanup(func() { db.SetChConnForTest(nil) })

	s := newClickHouseStore()
	ctx := context.Background()
	now := time.Now().UTC()

	_, err := s.DeletePingRecordsBefore(ctx, now)
	require.NoError(t, err)
	_, err = s.DeleteBefore(ctx, now)
	require.NoError(t, err)

	require.Len(t, mock.queries, 2)
	assert.Equal(t, "SELECT count() FROM of_node_ping_records WHERE recorded_at < ?", mock.queries[0])
	assert.Equal(t, "SELECT count() FROM of_node_access_logs WHERE logged_at < ?", mock.queries[1])
	require.Equal(t, []string{
		"ALTER TABLE of_node_ping_records MATERIALIZE TTL",
		"ALTER TABLE of_node_access_logs MATERIALIZE TTL",
	}, mock.execs)
}
