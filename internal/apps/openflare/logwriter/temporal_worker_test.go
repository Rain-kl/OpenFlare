// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/batchwriter"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTemporalWorkerUnavailable(t *testing.T) {
	// The scenario loader needs a writable temporary directory. A failed
	// startup must not appear healthy just because the output queue started.
	testdb.OpenMigratedSQLite(t)
	missing := filepath.Join(t.TempDir(), "missing")
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, missing)
	}
	out, err := batchwriter.New(batchwriter.Config{Name: "temporal_evidence", QueueSize: 2, MaxBatchSize: 1, FlushInterval: time.Second},
		func(context.Context, []m.TemporalEvidence) error { return nil })
	require.NoError(t, err)
	w := startTemporalWorker(t.Context(), out)
	defer func() { require.NoError(t, w.stop(t.Context())) }()
	require.Never(t, func() bool { return w.Stats().Running }, 250*time.Millisecond, 10*time.Millisecond)
	require.False(t, w.Stats().Running)
}

func TestTemporalWorker(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) { exerciseTemporalWorker(t, dialect) })
}

func exerciseTemporalWorker(t *testing.T, dialect string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
	store, err := logstore.Active(ctx)
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.AccessLogs.EnsurePartitions(ctx, now.Add(-time.Minute), now))
	began := make(chan struct{}, 2)

	out, err := batchwriter.New(batchwriter.Config{Name: "temporal_test", QueueSize: 2, MaxBatchSize: 1, MinBatchSize: 1, FlushInterval: time.Second, MaxFlushWait: time.Second}, newActiveStoreFlusher(func(s *logstore.Store, ctx context.Context, rows []m.TemporalEvidence) error {
		select {
		case began <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		return flushTemporal(ctx, s.AccessLogs, rows)
	}))
	require.NoError(t, err)
	w := startTemporalWorker(ctx, out)
	defer func() { _ = w.stop(ctx) }()
	require.Eventually(t, func() bool { return w.Stats().Running }, 3*time.Second, 10*time.Millisecond)
	defer logstore.SetAccessLogHooks(logstore.AccessLogHooks{})
	logstore.SetAccessLogHooks(logstore.AccessLogHooks{CommittedRequests: w.signals})
	now = time.Now().UTC().Truncate(time.Microsecond)
	d := logstore.AccessDelivery{NodeID: "test-edge", BatchID: strings.Repeat("a", 32), Digest: strings.Repeat("b", 64), IssuedAt: now.Unix(), ItemCount: 11}
	rows := make([]m.NodeAccessLog, d.ItemCount)
	for i := range rows {
		rows[i] = m.NodeAccessLog{NodeID: d.NodeID, Host: "demo.example", StatusCode: 429, LoggedAt: now, StartedAtUnixUs: now.Add(-9*time.Second).UnixMicro() - int64(i), Path: "/page", RequestID: fmt.Sprintf("%032x", len(rows)-i),
			SiteRouteID: 10, SiteReleaseSequence: 2, SitePayloadChecksum: d.Digest, RemoteAddr: "192.0.2.11", PeerAddr: "192.0.2.11", ClientIPSource: "peer"}
	}
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	select {
	case <-began:
	case <-time.After(8 * time.Second):
		t.Fatal("no evidence after event-time window")
	}
	require.True(t, w.Stats().Running)
	checkEvidenceOutage(t, d)
	for i := range rows {
		rows[i].ID = 0
	}
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))

	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyIntelligenceEngineEnabled, "false"))
	require.Eventually(t, func() bool { return !w.Stats().Running }, 5*time.Second, 50*time.Millisecond)
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyIntelligenceEngineEnabled, "true"))
	require.Eventually(t, func() bool { return w.Stats().Running }, 5*time.Second, 50*time.Millisecond)
	for {
		more, _, err := security.AnalyzeNextPage(ctx)
		require.NoError(t, err)
		if !more {
			break
		}
	}
	progress, err := security.ReadProgress(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, progress.Processed)
	require.False(t, progress.Processing)
	require.NoError(t, w.stop(ctx))
	require.False(t, w.Stats().Running)
	require.Empty(t, began)
	require.Zero(t, out.Stats().FlushErrors)
	got, err := store.AccessLogs.TemporalEvidence(ctx, m.TemporalQuery{RemoteAddr: rows[0].RemoteAddr, SiteRouteID: 10, Limit: 10})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, d.NodeID, got[0].NodeID)
	require.Equal(t, "openflare/repeated-429", got[0].Scenario)
	require.EqualValues(t, 11, got[0].EventCount)
	require.Equal(t, rows[0].StartedAtUnixUs, got[0].LoggedAt.UnixMicro())
	require.True(t, strings.HasSuffix(got[0].RequestIDs, rows[0].RequestID))
	require.Greater(t, got[0].AvailableAtUnixUs, now.UnixMicro())
}

type blockedTemporalStore struct {
	logstore.AccessLogStore
	began chan struct{}
}

func (s blockedTemporalStore) BatchInsertTemporal(ctx context.Context, _ []m.TemporalEvidence) error {
	close(s.began)
	<-ctx.Done()
	return ctx.Err()
}

func checkEvidenceOutage(t *testing.T, d logstore.AccessDelivery) {
	t.Helper()
	began := make(chan struct{})
	flush := newActiveStoreFlusher(func(s *logstore.Store, ctx context.Context, rows []m.TemporalEvidence) error {
		return flushTemporal(ctx, blockedTemporalStore{s.AccessLogs, began}, rows)
	})
	ctx, done := context.WithTimeout(t.Context(), 2*time.Second)
	defer done()
	result := make(chan error, 1)
	go func() { result <- flush(ctx, []m.TemporalEvidence{{}}) }()
	select {
	case <-began:
	case <-ctx.Done():
		t.Fatal("outage did not start")
	}
	ackCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	ok, err := logstore.AccessDeliveryCommitted(ackCtx, d)
	require.NoError(t, err)
	require.True(t, ok)
	require.ErrorIs(t, <-result, context.DeadlineExceeded)
}
