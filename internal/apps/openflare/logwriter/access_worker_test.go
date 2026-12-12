// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func memoryRow() []m.NodeAccessLog {
	return []m.NodeAccessLog{{NodeID: "memory-test", RequestID: "0123456789abcdef0123456789abcdef", Host: "unit.test",
		Path: "/benign", StatusCode: 200, LoggedAt: time.Now().UTC().Truncate(time.Microsecond)}}
}

func TestAccessDetailStateBudget(t *testing.T) {
	rows := memoryRow()
	base := deliverySize(rows)
	rows[0].DetailState = "not_observed"
	require.Equal(t, base+len(rows[0].DetailState), deliverySize(rows))
}

func memoryDelivery() logstore.AccessDelivery {
	return logstore.AccessDelivery{NodeID: "memory-test", BatchID: strings.Repeat("a", 32), Digest: strings.Repeat("b", 64), IssuedAt: time.Now().Unix(), ItemCount: 1}
}

func TestAccessOptionalBudget(t *testing.T) {
	for _, fits := range []bool{true, false} {
		ctx := t.Context()
		rows := memoryRow()
		rows[0].PendingDetail = &m.PendingRequestDetail{Projection: strings.Repeat("x", 1024)}
		if !fits {
			rows[0].WAFAudit = strings.Repeat("s", accessGroupBytes-deliverySize(rows))
		}
		summary := deliverySize(rows)
		expected := summary
		if fits {
			expected += attachmentSize(rows)
		}
		observed := make(chan bool, 1)
		w := startAccessWorker(ctx, time.Hour, func(_ context.Context, _ logstore.AccessDelivery, batch []m.NodeAccessLog) error {
			observed <- batch[0].PendingDetail != nil
			return nil
		})
		require.NoError(t, w.publish(ctx, memoryDelivery(), rows))
		require.EqualValues(t, expected, w.Stats().BufferedBytes)
		require.NoError(t, w.stop(ctx))
		require.Equal(t, fits, <-observed)
		require.Zero(t, w.Stats().BufferedBytes)
	}
}

func TestAccessMemoryWorker(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
		store, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		row := memoryRow()[0]
		d := memoryDelivery()
		require.NoError(t, store.AccessLogs.EnsurePartitions(ctx, row.LoggedAt, row.LoggedAt))
		build := func(bool) ([]*model.OpenFlareAccessLog, error) {
			return []*model.OpenFlareAccessLog{{NodeID: row.NodeID, RequestID: row.RequestID, LoggedAt: row.LoggedAt, Host: row.Host, Path: row.Path, StatusCode: 200}}, nil
		}
		// A primary outage must not fall back to a best-effort insert.
		primary := db.DB(ctx)
		db.SetDB(nil)
		ack, err := logstore.SubmitAccessDelivery(ctx, d, build)
		db.SetDB(primary)
		require.ErrorIs(t, err, db.ErrDatabaseNotInitialized)
		require.False(t, ack)
		// Interrupt a worker after admission but before processing and drop
		// its volatile state. Only an Edge replay can recover this batch.
		paused := make(chan struct{})
		first := startAccessWorker(ctx, time.Millisecond, func(work context.Context, _ logstore.AccessDelivery, _ []m.NodeAccessLog) error {
			close(paused)
			<-work.Done()
			return work.Err()
		})
		t.Cleanup(func() { logstore.SetAccessLogHooks(logstore.AccessLogHooks{}); _ = first.stop(context.Background()) })
		logstore.SetAccessLogHooks(logstore.AccessLogHooks{PendingAccessDelivery: first.pending, QueueAccessDelivery: first.publish})
		ack, err = logstore.SubmitAccessDelivery(ctx, d, build)
		require.NoError(t, err)
		require.False(t, ack)
		select {
		case <-paused:
		case <-time.After(time.Second):
			t.Fatal("no batch started")
		}
		start := time.Now()
		ack, err = logstore.SubmitAccessDelivery(ctx, d, func(bool) ([]*model.OpenFlareAccessLog, error) {
			t.Fatal("in-flight request was rebuilt")
			return nil, nil
		})
		require.NoError(t, err)
		require.False(t, ack)
		require.Less(t, time.Since(start), time.Second)
		conflict := d
		conflict.Digest = strings.Repeat("c", 64)
		ack, err = logstore.SubmitAccessDelivery(ctx, conflict, build)
		require.ErrorIs(t, err, logstore.ErrDeliveryConflict)
		require.False(t, ack)
		done, cancel := context.WithCancel(ctx)
		cancel()
		require.ErrorIs(t, first.stop(done), context.Canceled)
		require.NoError(t, first.stop(ctx))
		require.EqualValues(t, 1, first.Stats().FlushErrors)
		ack, err = logstore.AccessDeliveryCommitted(ctx, d)
		require.NoError(t, err)
		require.False(t, ack)
		w := startAccessWorker(ctx, accessFlushEvery, logstore.CommitAccessDelivery)
		t.Cleanup(func() { _ = w.stop(context.Background()) })
		logstore.SetAccessLogHooks(logstore.AccessLogHooks{PendingAccessDelivery: w.pending, QueueAccessDelivery: w.publish})
		ack, err = logstore.SubmitAccessDelivery(ctx, d, build)
		require.NoError(t, err)
		require.False(t, ack)
		require.Eventually(t, func() bool {
			ok, err := logstore.AccessDeliveryCommitted(ctx, d)
			return err == nil && ok
		}, 5*time.Second, 20*time.Millisecond)
		require.NoError(t, w.stop(ctx))
		ack, err = logstore.SubmitAccessDelivery(ctx, d, func(bool) ([]*model.OpenFlareAccessLog, error) {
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

func TestAccessBufferBounds(t *testing.T) {
	for _, tc := range []struct {
		name                string
		count, groups, size int
	}{
		{"groups", 1, accessMaxGroups, 0},
		{"rows", logstore.MaxAccessBatchItems, nodeAccessLogQueueSize / logstore.MaxAccessBatchItems, 0},
		{"bytes", 1, accessMaxBytes/(4<<20) - 1, 4 << 20},
		{"oversize", 1, 0, accessGroupBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			resume := make(chan struct{})
			var writes int
			w := startAccessWorker(ctx, time.Millisecond, func(work context.Context, _ logstore.AccessDelivery, _ []m.NodeAccessLog) error {
				select {
				case <-resume:
					writes++
					return nil
				case <-work.Done():
					return work.Err()
				}
			})
			t.Cleanup(func() { _ = w.stop(context.Background()) })
			d := memoryDelivery()
			d.ItemCount = tc.count
			payload := strings.Repeat("x", tc.size)
			rows := func() []m.NodeAccessLog {
				out := make([]m.NodeAccessLog, tc.count)
				out[0].WAFAudit = payload
				return out
			}
			for i := 1; i <= tc.groups; i++ {
				d.BatchID = fmt.Sprintf("%032x", i)
				require.NoError(t, w.publish(ctx, d, rows()))
				require.NoError(t, w.publish(ctx, d, rows()))
			}
			d.BatchID = fmt.Sprintf("%032x", tc.groups+1)
			require.ErrorIs(t, w.publish(ctx, d, rows()), errAccessBufferFull)
			stats := w.Stats()
			require.Equal(t, tc.groups, stats.Depth)
			require.EqualValues(t, 1, stats.Drops)
			require.LessOrEqual(t, stats.BufferedBytes, accessMaxBytes)
			if tc.groups > 0 {
				require.Positive(t, stats.BufferedBytes)
				require.Eventually(t, func() bool { return w.Stats().OldestMS > 0 }, time.Second, time.Millisecond)
			}
			close(resume)
			require.NoError(t, w.stop(ctx))
			require.Equal(t, tc.groups, writes)
			require.Zero(t, w.Stats().BufferedBytes)
			require.Zero(t, w.Stats().Depth)
		})
	}
}
