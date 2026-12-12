//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package testdb

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/migrator"
	"github.com/stretchr/testify/require"
)

// ConfigureClickHouse isolates one database on the explicit, dedicated test server.
// Callers must not run in parallel: config and the selected store are global.
func ConfigureClickHouse(t *testing.T) {
	t.Helper()
	addr := os.Getenv("OPENFLARE_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("no dedicated ClickHouse test server")
	}
	const defaultAccount = "default"
	ctx := context.Background()
	conn, err := clickhouse.Open(&clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Database: "default", Username: defaultAccount}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	name := fmt.Sprintf("test_logstore_%d", time.Now().UnixNano())
	require.NoError(t, conn.Exec(ctx, "CREATE DATABASE "+name))
	t.Cleanup(func() { require.NoError(t, conn.Exec(ctx, "DROP DATABASE "+name+" SYNC")) })
	prev := config.Config.ClickHouse
	config.Config.ClickHouse.Enabled = true
	config.Config.ClickHouse.Hosts = []string{addr}
	config.Config.ClickHouse.Database = name
	config.Config.ClickHouse.Username = defaultAccount
	config.Config.ClickHouse.Password = ""
	config.Config.ClickHouse.DialTimeout = 5
	t.Cleanup(func() { config.Config.ClickHouse = prev })
}

// OpenMigratedClickHouse installs a new test connection and checks migration idempotence.
func OpenMigratedClickHouse(t *testing.T) clickhouse.Conn {
	t.Helper()
	ConfigureClickHouse(t)
	require.True(t, migrator.MigrateClickHouse().Applied)
	require.False(t, migrator.MigrateClickHouse().Applied)
	ch, err := clickhouse.Open(db.NewClickHouseOptions(false))
	require.NoError(t, err)
	old := db.ChConn
	db.SetChConnForTest(ch)
	t.Cleanup(func() { db.SetChConnForTest(old); require.NoError(t, ch.Close()) })
	return ch
}
