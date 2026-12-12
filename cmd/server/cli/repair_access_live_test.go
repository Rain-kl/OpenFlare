//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/migrator"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func repairLab(t *testing.T) clickhouse.Conn {
	t.Helper()
	addr := os.Getenv("OPENFLARE_TEST_CLICKHOUSE_ADDR")
	host, _, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Skip("dedicated local ClickHouse required")
	}
	admin, err := clickhouse.Open(&clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Username: "default"}})
	require.NoError(t, err)
	name := fmt.Sprintf("test_access_repair_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec(t.Context(), "CREATE DATABASE "+name))
	previous := config.Config.ClickHouse
	t.Cleanup(func() {
		config.Config.ClickHouse = previous
		require.NoError(t, admin.Exec(context.Background(), "DROP DATABASE "+name+" SYNC"))
		require.NoError(t, admin.Close())
	})
	cfg := &config.Config.ClickHouse
	cfg.Enabled = true
	cfg.Hosts = []string{addr}
	cfg.Database = name
	cfg.Username = "default"
	cfg.Password = ""
	cfg.DialTimeout = 5
	require.True(t, migrator.MigrateClickHouse().Applied)
	ch, err := clickhouse.Open(db.NewClickHouseOptions(false))
	require.NoError(t, err)
	old := db.ChConn
	db.SetChConnForTest(ch)
	t.Cleanup(func() { db.SetChConnForTest(old); require.NoError(t, ch.Close()) })
	return ch
}

func TestAccessRepairFromSnapshot(t *testing.T) {
	ch := repairLab(t)
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, "clickhouse"))
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogRetentionDaysClickHouse, "3"))
		id := "repair-" + dialect
		require.NoError(t, cpnode.CreateNode(ctx, &cpnode.OpenFlareNode{NodeID: id, Name: id, NodeType: "edge_node", Engine: "pingora", AccessToken: "test-" + id, GeoManualOverride: true}))
		now := time.Now().UTC().Truncate(time.Second)
		const batch = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		entry := fmt.Sprintf(`{"host":"unit.test","path":"/sample?one=1&two=2","status_code":200,"logged_at_unix":%d}`, now.Unix())
		prefix := fmt.Sprintf(`{"batch_id":"%s","issued_at":%d,`, batch, now.Unix())
		wire := prefix + `"logs":[` + entry + `]}`
		snapshot := `[` + prefix + `"entries":[{"id":123,"log":` + entry + `}]}]`
		path := filepath.Join(t.TempDir(), "access-logs.inflight.json")
		require.NoError(t, os.WriteFile(path, []byte(snapshot), 0o600))
		row := m.NodeAccessLog{ID: 9876, NodeID: id, Host: "unit.test", Path: "/sample", StatusCode: 200, LoggedAt: now}
		if dialect == "postgres" {
			row.ID++
		}
		projection := sha256.New()
		enc := json.NewEncoder(projection)
		enc.SetEscapeHTML(false)
		require.NoError(t, enc.Encode(row))
		var origin string
		require.NoError(t, ch.QueryRow(ctx, "SELECT origin FROM of_access_hour_store").Scan(&origin))
		manifest := fmt.Sprintf(`{"origin":"%s","ids":[%d],"projection":"%x"}`, origin, row.ID, projection.Sum(nil))
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(wire)))
		require.NoError(t, conn.Exec("INSERT INTO w_access_delivery_receipts(node_id,batch_id,digest,issued_at,item_count,pending_ids) VALUES(?,?,?,?,?,?)", id, batch, digest, now.Unix(), 1, manifest).Error)
		run := func(more ...string) (string, error) {
			command := newRepairAccessCommand()
			var out bytes.Buffer
			command.SetOut(&out)
			command.SilenceErrors = true
			command.SilenceUsage = true
			command.SetArgs(append([]string{"--snapshot", path, "--node-id", id, "--batch-id", batch}, more...))
			err := command.ExecuteContext(ctx)
			return out.String(), err
		}
		checkCount := func(expected uint64) {
			var n uint64
			require.NoError(t, ch.QueryRow(ctx, "SELECT count() FROM of_node_access_logs WHERE node_id=?", id).Scan(&n))
			require.Equal(t, expected, n)
		}
		preview, err := run()
		require.NoError(t, err)
		require.NotContains(t, preview, "sample")
		_, fingerprint, ok := strings.Cut(strings.TrimSpace(preview), "fingerprint=")
		require.True(t, ok)
		checkCount(0)
		require.NoError(t, os.WriteFile(path, []byte(strings.Replace(snapshot, "one=1", "one=2", 1)), 0o600))
		_, err = run("--apply", fingerprint, "--writers-stopped")
		require.Error(t, err)
		checkCount(0)
		require.NoError(t, os.WriteFile(path, []byte(snapshot), 0o600))
		hosts := config.Config.ClickHouse.Hosts
		config.Config.ClickHouse.Hosts = []string{hosts[0], hosts[0]}
		_, err = run("--apply", fingerprint, "--writers-stopped")
		config.Config.ClickHouse.Hosts = hosts
		require.Error(t, err)
		checkCount(0)
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, "migrating"))
		_, err = run("--apply", fingerprint, "--writers-stopped")
		require.Error(t, err)
		checkCount(0)
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
		report, err := run("--apply", fingerprint, "--writers-stopped")
		require.NoError(t, err)
		require.Contains(t, report, "Verified and committed")
		checkCount(1)
		_, err = run("--apply", fingerprint, "--writers-stopped")
		require.Error(t, err)
		checkCount(1)
	})
}
