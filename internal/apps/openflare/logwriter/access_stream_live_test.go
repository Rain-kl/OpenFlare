//go:build live_valkey

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

var errBeforeDelete = errors.New("interruption before removing payload")

type beforeDelete struct{ armed atomic.Bool }

func (*beforeDelete) DialHook(next redis.DialHook) redis.DialHook { return next }
func (*beforeDelete) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (b *beforeDelete) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if b.armed.Load() && cmd.Name() == "evalsha" && cmd.Args()[1] == cleanAccessBatches.Hash() {
			return errBeforeDelete
		}
		return next(ctx, cmd)
	}
}

func TestAccessStreamRecovery(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx, dir := t.Context(), t.TempDir()
		store, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		rows := streamRow()
		row := rows[0]
		require.NoError(t, store.AccessLogs.EnsurePartitions(ctx, row.LoggedAt, row.LoggedAt))
		c, stop := startTestValkey(t, dir)
		hook := &beforeDelete{}
		c.AddHook(hook)
		q, err := NewAccessStream(ctx, c, syntheticKey)
		require.NoError(t, err)
		require.NoError(t, q.Publish(ctx, rows))
		progress, err := q.ConsumeOne(ctx, "first", func(ctx context.Context, batch []m.NodeAccessLog) error {
			err := store.AccessLogs.BatchInsertNodeAccessLogs(ctx, batch)
			hook.armed.Store(err == nil)
			return err
		})
		require.ErrorIs(t, err, errBeforeDelete)
		require.True(t, progress)
		pending, err := c.XPending(ctx, q.key, accessGroup).Result()
		require.NoError(t, err)
		require.Zero(t, pending.Count)
		require.EqualValues(t, 1, c.XLen(ctx, q.key).Val())
		require.EqualValues(t, 1, c.SCard(ctx, q.keys()[1]).Val())
		stop()

		c, _ = startTestValkey(t, dir)
		require.EqualValues(t, 1, c.XLen(ctx, q.key).Val())
		q, err = NewAccessStream(ctx, c, syntheticKey)
		require.NoError(t, err)
		progress, err = q.ConsumeOne(ctx, "second", store.AccessLogs.BatchInsertNodeAccessLogs)
		require.NoError(t, err)
		require.False(t, progress)
		require.Zero(t, c.XLen(ctx, q.key).Val())
		require.Zero(t, c.SCard(ctx, q.keys()[1]).Val())
		total, _, _, err := store.AccessLogs.Count(ctx, model.OpenFlareAccessLogQuery{RequestID: row.RequestID})
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
		hours, err := store.Observability.ListAccessLogHourly(ctx, row.NodeID, row.LoggedAt.Add(-time.Hour))
		require.NoError(t, err)
		require.Len(t, hours, 1)
		require.EqualValues(t, 1, hours[0].RequestCount)
	})
}

func TestAccessStreamCapacity(t *testing.T) {
	ctx := t.Context()
	c, _ := startTestValkey(t, t.TempDir())
	q, err := NewAccessStream(ctx, c, syntheticKey)
	require.NoError(t, err)
	q.capacity = 3
	rows := streamRow()
	require.NoError(t, q.Publish(ctx, rows))
	stalled := errors.New("waiting for log storage")
	progress, err := q.ConsumeOne(ctx, "slow", func(context.Context, []m.NodeAccessLog) error { return stalled })
	require.ErrorIs(t, err, stalled)
	require.False(t, progress)
	for range q.capacity - 1 {
		require.NoError(t, q.Publish(ctx, streamRow()))
	}
	require.ErrorIs(t, q.Publish(ctx, streamRow()), ErrAccessStreamFull)
	large := streamRow()
	large[0].Path = strings.Repeat("x", accessBatchBytes)
	require.ErrorIs(t, q.Publish(ctx, large), ErrAccessBatchSize)
	require.ErrorIs(t, q.Publish(ctx, make([]m.NodeAccessLog, accessBatchLimit+1)), ErrAccessBatchSize)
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
	accept := func(_ context.Context, batch []m.NodeAccessLog) error {
		require.Equal(t, rows, batch)
		return nil
	}
	progress, err = other.ConsumeOne(ctx, "wrong-key", accept)
	require.Error(t, err)
	require.False(t, progress)
	require.EqualValues(t, q.capacity, c.XLen(ctx, q.key).Val())
	q.minIdle = 0
	progress, err = q.ConsumeOne(ctx, "recovered", accept)
	require.NoError(t, err)
	require.True(t, progress)
	require.NoError(t, q.Publish(ctx, streamRow()))
	require.EqualValues(t, q.capacity, c.XLen(ctx, q.key).Val())
}

func TestAccessStreamMissingPayload(t *testing.T) {
	ctx := t.Context()
	c, _ := startTestValkey(t, t.TempDir())
	q, err := NewAccessStream(ctx, c, syntheticKey)
	require.NoError(t, err)
	require.NoError(t, q.Publish(ctx, streamRow()))
	msg, err := q.next(ctx, "slow")
	require.NoError(t, err)
	require.NotNil(t, msg)
	require.NoError(t, c.XDel(ctx, q.key, msg.ID).Err())
	q.minIdle = 0
	_, err = q.next(ctx, "other")
	require.ErrorIs(t, err, errAccessGap)
}
