// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type chMaintenanceMockConn struct {
	chMockConn
	execs    []string
	execArgs [][]any
}

func (m *chMaintenanceMockConn) QueryRow(_ context.Context, query string, args ...any) driver.Row {
	m.queries = append(m.queries, query)
	m.queryArgs = append(m.queryArgs, args)
	return expiredRows{}
}

func (m *chMaintenanceMockConn) Exec(_ context.Context, query string, args ...any) error {
	m.execs = append(m.execs, query)
	m.execArgs = append(m.execArgs, args)
	return nil
}

type expiredRows struct{ chWildcardCountRow }

func (expiredRows) Scan(dest ...any) error {
	*dest[0].(*uint64) = 1
	return nil
}

func TestClickHouseUsesRequestedRetentionCutoff(t *testing.T) {
	ResetForTest()
	SetConfigReader(func(_ context.Context, _ string) (string, error) { return "", nil })
	defer ResetForTest()

	mock := &chMaintenanceMockConn{}
	db.SetChConnForTest(mock)
	t.Cleanup(func() { db.SetChConnForTest(nil) })

	s := newClickHouseStore()
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 0, 0, 0, 123456000, time.UTC)

	_, err := s.DeletePingRecordsBefore(ctx, now)
	require.NoError(t, err)
	_, err = s.DeleteBefore(ctx, now)
	require.NoError(t, err)

	require.Len(t, mock.queries, 2)
	assert.Equal(t, "SELECT count() FROM of_node_ping_records WHERE recorded_at < ?", mock.queries[0])
	assert.Equal(t, "SELECT count() FROM of_node_access_logs WHERE logged_at < fromUnixTimestamp64Micro(?, 'UTC')", mock.queries[1])
	require.Equal(t, []string{
		"DELETE FROM of_node_ping_records WHERE recorded_at < ? SETTINGS lightweight_deletes_sync = 1",
		"DELETE FROM of_node_access_logs WHERE logged_at < fromUnixTimestamp64Micro(?, 'UTC') SETTINGS lightweight_deletes_sync = 1",
	}, mock.execs)
	require.Equal(t, [][]any{{now}, {now.UnixMicro()}}, mock.execArgs)
}
