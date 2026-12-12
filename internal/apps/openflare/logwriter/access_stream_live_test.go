//go:build live_valkey

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Start only our own loopback fixture; no external endpoint or existing data.
func startTestValkey(t *testing.T, dir string) (*redis.Client, func()) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	addr := listener.Addr().String()
	host, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	secret := rand.Text()
	require.NoError(t, listener.Close())
	command := exec.CommandContext(t.Context(), "valkey-server", "--bind", host, "--port", port, "--save", "",
		"--dir", dir, "--appendonly", "yes", "--appendfsync", "always", "--requirepass", secret,
		"--logfile", filepath.Join(dir, "server.log"))
	require.NoError(t, command.Start())
	c := redis.NewClient(&redis.Options{Addr: addr, Password: secret, MaxRetries: -1, DialTimeout: time.Second})
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		_ = c.Close()
		_ = command.Process.Kill() // Abrupt stop exercises AOF recovery, not a clean shutdown.
		_ = command.Wait()
	}
	t.Cleanup(stop)
	require.Eventually(t, func() bool { return c.Ping(t.Context()).Err() == nil }, 5*time.Second, 20*time.Millisecond)
	info, err := c.Info(t.Context(), "server").Result()
	require.NoError(t, err)
	require.Contains(t, info, "valkey_version:8.0.")
	return c, stop
}

const syntheticKey = "local stream contract fixture"

func streamRow() []m.NodeAccessLog {
	return []m.NodeAccessLog{{NodeID: "stream-test", RequestID: "0123456789abcdef0123456789abcdef", Host: "unit.test",
		Path: "/benign", StatusCode: 200, LoggedAt: time.Now().UTC().Truncate(time.Microsecond)}}
}

func streamDelivery() logstore.AccessDelivery {
	return logstore.AccessDelivery{NodeID: "stream-test", BatchID: strings.Repeat("a", 32), Digest: strings.Repeat("b", 64), IssuedAt: time.Now().Unix(), ItemCount: 1}
}

var errInterrupted = errors.New("interruption after committing request")

type interruptCommit struct{ beforeACK, committed bool }

func (*interruptCommit) DialHook(next redis.DialHook) redis.DialHook { return next }
func (*interruptCommit) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (b *interruptCommit) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "evalsha" {
			switch cmd.Args()[1] {
			case acknowledgeAccessBatch.Hash():
				if b.beforeACK {
					return errInterrupted
				}
				b.committed = true
			case cleanAccessBatches.Hash():
				if b.committed {
					return errInterrupted
				}
			}
		}
		return next(ctx, cmd)
	}
}

func TestAccessStreamRecovery(t *testing.T) {
	for _, beforeACK := range []bool{true, false} {
		phase := "after-ack"
		if beforeACK {
			phase = "before-ack"
		}
		t.Run(phase, func(t *testing.T) {
			testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
				ctx := t.Context()
				require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
				require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
				store, err := logstore.BuildForMigration(ctx, dialect)
				require.NoError(t, err)
				exerciseCommittedRestart(t, store, beforeACK)
			})
		})
	}
}

func exerciseCommittedRestart(t *testing.T, store *logstore.Store, beforeACK bool) {
	t.Helper()
	ctx, dir := t.Context(), t.TempDir()
	d, rows := streamDelivery(), streamRow()
	row := rows[0]
	require.NoError(t, store.AccessLogs.EnsurePartitions(ctx, row.LoggedAt, row.LoggedAt))
	c, stop := startTestValkey(t, dir)
	c.AddHook(&interruptCommit{beforeACK: beforeACK})
	q, err := NewAccessStream(ctx, c, syntheticKey)
	require.NoError(t, err)
	require.NoError(t, q.Publish(ctx, d, rows))
	require.NoError(t, logstore.BeginMigration(ctx))
	progress, err := q.ConsumeOne(ctx, "frozen")
	require.ErrorIs(t, err, logstore.ErrMigrating)
	require.False(t, progress)
	require.EqualValues(t, 1, c.XLen(ctx, q.key).Val())
	require.NoError(t, logstore.FinishMigration(ctx, ""))
	q.minIdle = 0
	committed, err := logstore.AccessDeliveryCommitted(ctx, d)
	require.NoError(t, err)
	require.False(t, committed, "AOF is not a database receipt")
	progress, err = q.ConsumeOne(ctx, "first")
	require.ErrorIs(t, err, errInterrupted)
	require.True(t, progress)
	committed, err = logstore.AccessDeliveryCommitted(ctx, d)
	require.NoError(t, err)
	require.True(t, committed)
	pending, err := c.XPending(ctx, q.key, accessGroup).Result()
	require.NoError(t, err)
	require.EqualValues(t, 1, c.XLen(ctx, q.key).Val())
	require.Equal(t, beforeACK, pending.Count == 1)
	require.Equal(t, !beforeACK, c.SCard(ctx, q.keys()[1]).Val() == 1)
	stop()

	c, _ = startTestValkey(t, dir)
	require.EqualValues(t, 1, c.XLen(ctx, q.key).Val())
	q, err = NewAccessStream(ctx, c, syntheticKey)
	require.NoError(t, err)
	q.minIdle = 0
	progress, err = q.ConsumeOne(ctx, "second")
	require.NoError(t, err)
	require.Equal(t, beforeACK, progress)
	require.Zero(t, c.XLen(ctx, q.key).Val())
	require.Zero(t, c.SCard(ctx, q.keys()[1]).Val())
	total, _, _, err := store.AccessLogs.Count(ctx, model.OpenFlareAccessLogQuery{RequestID: row.RequestID})
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	hours, err := store.Observability.ListAccessLogHourly(ctx, row.NodeID, row.LoggedAt.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, hours, 1)
	require.EqualValues(t, 1, hours[0].RequestCount)
}

func TestAccessStreamWorker(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
		store, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		row := streamRow()[0]
		d := streamDelivery()
		require.NoError(t, store.AccessLogs.EnsurePartitions(ctx, row.LoggedAt, row.LoggedAt))
		build := func() ([]*model.OpenFlareAccessLog, error) {
			return []*model.OpenFlareAccessLog{{NodeID: row.NodeID, RequestID: row.RequestID, LoggedAt: row.LoggedAt, Host: row.Host, Path: row.Path, StatusCode: 200}}, nil
		}
		c, _ := startTestValkey(t, t.TempDir())
		w := startAccessWorker(ctx, c, syntheticKey)
		t.Cleanup(func() { logstore.SetAccessLogHooks(logstore.AccessLogHooks{}); _ = w.stop(context.Background()) })
		logstore.SetAccessLogHooks(logstore.AccessLogHooks{QueueAccessDelivery: w.publish})
		require.Eventually(t, func() bool { return w.active.Load() != nil }, 3*time.Second, 10*time.Millisecond)
		ack, err := logstore.SubmitAccessDelivery(ctx, d, build)
		require.NoError(t, err)
		require.False(t, ack)
		require.Eventually(t, func() bool {
			ok, err := logstore.AccessDeliveryCommitted(ctx, d)
			return err == nil && ok
		}, 5*time.Second, 20*time.Millisecond)
		require.NoError(t, w.stop(ctx))
		ack, err = logstore.SubmitAccessDelivery(ctx, d, func() ([]*model.OpenFlareAccessLog, error) {
			t.Fatal("committed records should not be enriched twice")
			return nil, nil
		})
		require.NoError(t, err)
		require.True(t, ack)
		d.BatchID = strings.Repeat("b", 32)
		ack, err = logstore.SubmitAccessDelivery(ctx, d, build)
		require.ErrorIs(t, err, logstore.ErrDeliveryUnavailable)
		require.False(t, ack)
		total, _, _, err := store.AccessLogs.Count(ctx, model.OpenFlareAccessLogQuery{NodeID: row.NodeID})
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
	})
}

func TestAccessStreamCapacity(t *testing.T) {
	ctx := t.Context()
	c, _ := startTestValkey(t, t.TempDir())
	q, err := NewAccessStream(ctx, c, syntheticKey)
	require.NoError(t, err)
	q.capacity = 3
	d, rows := streamDelivery(), streamRow()
	require.NoError(t, q.Publish(ctx, d, rows))
	// The first receiver stalls after reading the payload, before DB commit.
	first, err := q.next(ctx, "slow")
	require.NoError(t, err)
	require.NotNil(t, first)
	for range q.capacity - 1 {
		require.NoError(t, q.Publish(ctx, d, streamRow()))
	}
	require.ErrorIs(t, q.Publish(ctx, d, streamRow()), ErrAccessStreamFull)
	large := streamRow()
	random := make([]byte, accessBatchBytes)
	_, err = rand.Read(random)
	require.NoError(t, err)
	large[0].Path = hex.EncodeToString(random)
	require.ErrorIs(t, q.Publish(ctx, d, large), ErrAccessBatchSize)
	require.ErrorIs(t, q.Publish(ctx, d, make([]m.NodeAccessLog, accessBatchLimit+1)), ErrAccessBatchSize)
	pending, err := c.XPending(ctx, q.key, accessGroup).Result()
	require.NoError(t, err)
	require.EqualValues(t, 1, pending.Count)
	items, err := c.XRange(ctx, q.key, "-", "+").Result()
	require.NoError(t, err)
	require.Len(t, items, q.capacity)
	require.NotContains(t, items[0].Values["v1"], rows[0].Path)
	require.NotContains(t, items[0].Values["v1"], rows[0].RequestID)
	other, err := NewAccessStream(ctx, c, "other synthetic key")
	require.NoError(t, err)
	other.minIdle = 0
	progress, err := other.ConsumeOne(ctx, "wrong-key")
	require.Error(t, err)
	require.False(t, progress)
	require.EqualValues(t, q.capacity, c.XLen(ctx, q.key).Val())
	q.minIdle = 0
	recovered, err := q.next(ctx, "recovered")
	require.NoError(t, err)
	require.NotNil(t, recovered)
	require.Equal(t, first.ID, recovered.ID)
	item, err := q.decode(recovered)
	require.NoError(t, err)
	require.Equal(t, rows, item.Rows)
	require.Equal(t, d, item.Delivery)
}

func TestAccessStreamMissingPayload(t *testing.T) {
	ctx := t.Context()
	c, _ := startTestValkey(t, t.TempDir())
	q, err := NewAccessStream(ctx, c, syntheticKey)
	require.NoError(t, err)
	require.NoError(t, q.Publish(ctx, streamDelivery(), streamRow()))
	msg, err := q.next(ctx, "slow")
	require.NoError(t, err)
	require.NotNil(t, msg)
	require.NoError(t, c.XDel(ctx, q.key, msg.ID).Err())
	q.minIdle = 0
	_, err = q.next(ctx, "other")
	require.ErrorIs(t, err, errAccessGap)
}
