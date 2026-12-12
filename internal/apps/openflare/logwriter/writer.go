// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package logwriter queues OpenFlare ClickHouse writes and flushes them through
// internal/infra/persistence/batchwriter with per-table writer instances.
package logwriter

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/batchwriter"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	// Observability traffic is sparse (heartbeat ~10s/node). Prefer larger batches to
	// cut ClickHouse parts/merges; MaxFlushWait bounds visibility lag for single-node labs.
	observabilityQueueSize    = 5_000
	observabilityMaxBatchSize = 500
	observabilityMinBatchSize = 20
	observabilityFlushEvery   = 10 * time.Second
	observabilityMaxFlushWait = 30 * time.Second

	nodeAccessLogQueueSize    = 10_000
	nodeAccessLogMaxBatchSize = 1_000
	nodeAccessLogMinBatchSize = 50
	nodeAccessLogFlushEvery   = 2 * time.Second
	nodeAccessLogMaxFlushWait = 5 * time.Second

	// flushAttempts is total tries (1 initial + short retries) before giving up a batch.
	flushAttempts     = 2
	flushRetryBackoff = 50 * time.Millisecond
	maxMigrationWait  = 30 * time.Minute
)

var (
	initOnce sync.Once

	metricSnapshotWriter        *batchwriter.Writer[analyticsmodel.NodeMetricSnapshot]
	pingRecordWriter            *batchwriter.Writer[analyticsmodel.NodePingRecord]
	networkQualitySampleWriter  *batchwriter.Writer[analyticsmodel.NetworkQualitySample]
	computeMetricSnapshotWriter *batchwriter.Writer[analyticsmodel.ComputeMetricSnapshot]
	dnsMetricSnapshotWriter     *batchwriter.Writer[analyticsmodel.DNSMetricSnapshot]
	nodeAccessLogWriter         *batchwriter.Writer[analyticsmodel.NodeAccessLog]

	temporal            *temporalWorker
	deliveryWriter      *accessWorker
	metricSnapshotDedup *dedupSet
)

// Init starts OpenFlare log batch writers. Safe to call multiple times.
// Writers always initialize regardless of ClickHouse.enabled; the active log
// store is resolved via logstore at flush time (PG/SQLite when CH is not active).
func Init(ctx context.Context) {
	initOnce.Do(func() {
		metricSnapshotDedup = newDedupSet()

		metricSnapshotWriter = mustNewObservabilityWriter(
			"metric_snapshots",
			newActiveStoreFlusher(func(s *logstore.Store, ctx context.Context, rows []analyticsmodel.NodeMetricSnapshot) error {
				return logstore.InsertActiveCapacitySnapshots(ctx, s, rows)
			}),
			metricSnapshotDedup,
			metricSnapshotKey,
		)
		pingRecordWriter = mustNewObservabilityWriter(
			"ping_records",
			newActiveStoreFlusher(func(s *logstore.Store, ctx context.Context, rows []analyticsmodel.NodePingRecord) error {
				return s.Observability.BatchInsertNodePingRecords(ctx, rows)
			}),
			nil,
			nil,
		)
		networkQualitySampleWriter = mustNewObservabilityWriter(
			"network_quality_samples",
			newActiveStoreFlusher(func(s *logstore.Store, ctx context.Context, rows []analyticsmodel.NetworkQualitySample) error {
				return s.Observability.BatchInsertNetworkQualitySamples(ctx, rows)
			}),
			nil,
			nil,
		)
		dnsMetricSnapshotWriter = mustNewObservabilityWriter(
			"dns_metric_snapshots",
			newActiveStoreFlusher(func(s *logstore.Store, ctx context.Context, rows []analyticsmodel.DNSMetricSnapshot) error {
				return s.Observability.BatchInsertDNSMetricSnapshots(ctx, rows)
			}),
			nil,
			nil,
		)
		computeMetricSnapshotWriter = mustNewObservabilityWriter(
			"compute_metric_snapshots",
			newActiveStoreFlusher(func(s *logstore.Store, ctx context.Context, rows []analyticsmodel.ComputeMetricSnapshot) error {
				return s.Observability.BatchInsertComputeMetricSnapshots(ctx, rows)
			}),
			nil,
			nil,
		)
		nodeAccessLogWriter = mustNewNodeAccessLogWriter()

		metricSnapshotWriter.Start(ctx)
		pingRecordWriter.Start(ctx)
		networkQualitySampleWriter.Start(ctx)
		dnsMetricSnapshotWriter.Start(ctx)
		computeMetricSnapshotWriter.Start(ctx)
		nodeAccessLogWriter.Start(ctx)

		temporal = startTemporalWorker(ctx, mustNewObservabilityWriter("temporal_evidence", newActiveStoreFlusher(func(s *logstore.Store, ctx context.Context, rows []analyticsmodel.TemporalEvidence) error {
			return flushTemporal(ctx, s.AccessLogs, rows)
		}), nil, nil))
		deliveryWriter = startAccessWorker(ctx, accessFlushEvery, logstore.CommitAccessDelivery)
		wireModelInsertHooks()
	})
}

// Stop drains all OpenFlare ClickHouse writers.
func Stop(ctx context.Context) error {
	firstErr := errors.Join(deliveryWriter.stop(ctx), temporal.stop(ctx))
	if !running() {
		return firstErr
	}

	for _, writer := range []batchStopper{
		metricSnapshotWriter,
		pingRecordWriter,
		networkQualitySampleWriter,
		dnsMetricSnapshotWriter,
		computeMetricSnapshotWriter,
		nodeAccessLogWriter,
	} {
		if writer == nil {
			continue
		}
		if err := writer.Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// WriterStats returns queue depth and failure counters for all OpenFlare writers.
func WriterStats() []batchwriter.Stats {
	writers := []statsProvider{
		metricSnapshotWriter,
		pingRecordWriter,
		networkQualitySampleWriter,
		dnsMetricSnapshotWriter,
		computeMetricSnapshotWriter,
		nodeAccessLogWriter,
		deliveryWriter,
	}
	if temporal != nil {
		writers = append(writers, temporal.writer)
	}
	out := make([]batchwriter.Stats, 0, len(writers))
	for _, w := range writers {
		if w == nil {
			continue
		}
		out = append(out, w.Stats())
	}
	return out
}

// QueueMetricSnapshot enqueues a metric snapshot for asynchronous flush.
func QueueMetricSnapshot(snapshot analyticsmodel.NodeMetricSnapshot) {
	// Keep one raw ID across this queue's retries; a new process receiving the same
	// no-ID event may allocate another raw ID, but its capacity identity stays natural.
	if snapshot.ID == 0 {
		snapshot.CapacityNaturalIdentity = true
		snapshot.ID = idgen.NextUint64ID()
	}
	queueWithDedup(metricSnapshotWriter, metricSnapshotDedup, metricSnapshotKey(snapshot), snapshot)
}

// QueuePingRecord enqueues a node latency probe record for asynchronous flush.
func QueuePingRecord(row analyticsmodel.NodePingRecord) {
	tryEnqueue(pingRecordWriter, row)
}

// QueueNetworkQualitySample enqueues a network quality sample for asynchronous flush.
func QueueNetworkQualitySample(row analyticsmodel.NetworkQualitySample) {
	tryEnqueue(networkQualitySampleWriter, row)
}

// QueueDNSMetricSnapshot enqueues a SmartDNS instance metric snapshot for asynchronous flush.
func QueueDNSMetricSnapshot(row analyticsmodel.DNSMetricSnapshot) {
	tryEnqueue(dnsMetricSnapshotWriter, row)
}

func tryEnqueue[T any](writer *batchwriter.Writer[T], row T) {
	if writer == nil {
		return
	}
	writer.TryEnqueue(row)
}

// QueueNodeAccessLogs enqueues node access logs for asynchronous flush.
func QueueNodeAccessLogs(logs []analyticsmodel.NodeAccessLog) {
	if nodeAccessLogWriter == nil || len(logs) == 0 {
		return
	}
	for _, logItem := range logs {
		nodeAccessLogWriter.TryEnqueue(logItem)
	}
}

func queueWithDedup[T any](writer *batchwriter.Writer[T], dedup *dedupSet, key string, item T) {
	if writer == nil {
		return
	}
	// Mark first so concurrent duplicates still collapse; release on enqueue failure
	// so a full queue does not permanently suppress the item.
	if !dedup.markIfNew(key) {
		return
	}
	if !writer.TryEnqueue(item) {
		dedup.unmark(key)
	}
}

func mustNewObservabilityWriter[T any](
	name string,
	flush batchwriter.FlushFunc[T],
	dedup *dedupSet,
	keyFn func(T) string,
) *batchwriter.Writer[T] {
	cfg := batchwriter.Config{
		Name:          name,
		QueueSize:     observabilityQueueSize,
		MaxBatchSize:  observabilityMaxBatchSize,
		MinBatchSize:  observabilityMinBatchSize,
		FlushInterval: observabilityFlushEvery,
		MaxFlushWait:  observabilityMaxFlushWait,
	}
	writer, err := batchwriter.New(
		cfg,
		flush,
		withObservabilityDropHandler[T](name),
		batchwriter.WithFlushErrorHandler[T](func(ctx context.Context, items []T, err error) {
			logger.ErrorF(ctx, "[OpenFlare] flush %s failed (batch=%d): %v", name, len(items), err)
			if dedup == nil || keyFn == nil {
				return
			}
			for _, item := range items {
				dedup.unmark(keyFn(item))
			}
		}),
	)
	if err != nil {
		panic(fmt.Sprintf("openflare logwriter %s: %v", name, err))
	}
	return writer
}

func mustNewNodeAccessLogWriter() *batchwriter.Writer[analyticsmodel.NodeAccessLog] {
	cfg := batchwriter.Config{
		Name:          "node_access_logs",
		QueueSize:     nodeAccessLogQueueSize,
		MaxBatchSize:  nodeAccessLogMaxBatchSize,
		MinBatchSize:  nodeAccessLogMinBatchSize,
		FlushInterval: nodeAccessLogFlushEvery,
		MaxFlushWait:  nodeAccessLogMaxFlushWait,
	}
	writer, err := batchwriter.New[analyticsmodel.NodeAccessLog](
		cfg,
		newActiveStoreFlusher(func(s *logstore.Store, ctx context.Context, rows []analyticsmodel.NodeAccessLog) error {
			return s.AccessLogs.BatchInsertNodeAccessLogs(ctx, rows)
		}),
		batchwriter.WithDropHandler[analyticsmodel.NodeAccessLog](func(item analyticsmodel.NodeAccessLog) {
			logger.WarnF(context.Background(), "[OpenFlare] node access log queue full, dropping log for node %s path %s", item.NodeID, item.Path)
		}),
		batchwriter.WithFlushErrorHandler[analyticsmodel.NodeAccessLog](func(ctx context.Context, items []analyticsmodel.NodeAccessLog, err error) {
			logger.ErrorF(ctx, "[OpenFlare] flush node access logs failed (batch=%d): %v", len(items), err)
		}),
	)
	if err != nil {
		panic(fmt.Sprintf("openflare logwriter node_access_logs: %v", err))
	}
	return writer
}

func withObservabilityDropHandler[T any](name string) batchwriter.Option[T] {
	return batchwriter.WithDropHandler(func(_ T) {
		logger.WarnF(context.Background(), "[OpenFlare] %s queue full, dropping observability item", name)
	})
}

// withFlushRetries wraps a flush function with a short retry to ride out brief CH blips.
func withFlushRetries[T any](flush batchwriter.FlushFunc[T]) batchwriter.FlushFunc[T] {
	return func(ctx context.Context, items []T) error {
		var err error
		for attempt := 1; attempt <= flushAttempts; attempt++ {
			err = flush(ctx, items)
			if err == nil {
				return nil
			}
			if attempt == flushAttempts || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, logstore.ErrRequestCommitUnknown) {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(flushRetryBackoff * time.Duration(attempt)):
			}
		}
		return err
	}
}

func wireModelInsertHooks() {
	logstore.SetObservabilityHooks(logstore.ObservabilityHooks{
		QueueMetricSnapshot:       QueueMetricSnapshot,
		QueuePingRecord:           QueuePingRecord,
		QueueNetworkQualitySample: QueueNetworkQualitySample,
		QueueDNSMetricSnapshot:    QueueDNSMetricSnapshot,
		QueueComputeMetricSnapshot: func(row analyticsmodel.ComputeMetricSnapshot) {
			tryEnqueue(computeMetricSnapshotWriter, row)
		},
	})
	logstore.SetAccessLogHooks(logstore.AccessLogHooks{
		CommittedRequests:     temporal.signals,
		QueueNodeAccessLogs:   QueueNodeAccessLogs,
		QueueAccessDelivery:   deliveryWriter.publish,
		QueueAccessReadback:   deliveryWriter.readback,
		PendingAccessDelivery: deliveryWriter.pending,
	})
}

// newActiveStoreFlusher 构造经 logstore.Active 写入当前激活日志库的通用批写回调。
func newActiveStoreFlusher[T any](insert func(*logstore.Store, context.Context, []T) error) batchwriter.FlushFunc[T] {
	return withFlushRetries(func(ctx context.Context, rows []T) error {
		// Existing batches stay in memory during a migration and resolve the active
		// database again when the freeze lifts.
		ctx, cancel := context.WithTimeout(ctx, maxMigrationWait)
		defer cancel()
		for {
			err := logstore.WriteActive(ctx, func(ctx context.Context, store *logstore.Store) error {
				return insert(store, ctx, rows)
			})
			if !errors.Is(err, logstore.ErrMigrating) || errors.Is(err, logstore.ErrRequestCommitUnknown) {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	})
}

func metricSnapshotKey(snapshot analyticsmodel.NodeMetricSnapshot) string {
	id := snapshot.ID
	if snapshot.CapacityNaturalIdentity {
		id = 0
	}
	// De-duplicate only full immutable observations, not all events sharing a clock
	// tick. A differing payload must reach storage. Arrival time and transport IDs
	// are not producer attributes. Fixed-width fields plus one suffix need no hash.
	values := [...]uint64{
		id, signedMetricBits(snapshot.CapturedAt.Unix()), signedMetricBits(int64(snapshot.CapturedAt.Nanosecond())),
		math.Float64bits(snapshot.CPUUsagePercent), math.Float64bits(snapshot.GPUUsagePercent), signedMetricBits(snapshot.MemoryUsedBytes), signedMetricBits(snapshot.MemoryTotalBytes),
		signedMetricBits(snapshot.SwapUsedBytes), signedMetricBits(snapshot.SwapTotalBytes), math.Float64bits(snapshot.Load1), math.Float64bits(snapshot.Load5), math.Float64bits(snapshot.Load15), math.Float64bits(snapshot.Temp),
		signedMetricBits(snapshot.StorageUsedBytes), signedMetricBits(snapshot.StorageTotalBytes), signedMetricBits(snapshot.DiskReadBytes), signedMetricBits(snapshot.DiskWriteBytes), signedMetricBits(snapshot.NetIn), signedMetricBits(snapshot.NetOut), signedMetricBits(snapshot.NetworkTxBytes), signedMetricBits(snapshot.NetworkRxBytes),
		signedMetricBits(int64(snapshot.ProcessCount)), signedMetricBits(int64(snapshot.TCPConnections)), signedMetricBits(int64(snapshot.UDPConnections)), signedMetricBits(snapshot.UptimeSeconds),
	}
	b := make([]byte, 0, len(values)*8+len(snapshot.NodeID))
	for _, v := range values {
		b = binary.LittleEndian.AppendUint64(b, v)
	}
	return string(append(b, snapshot.NodeID...))
}

type batchStopper interface {
	Stop(ctx context.Context) error
}

type statsProvider interface {
	Stats() batchwriter.Stats
}

func running() bool {
	return metricSnapshotWriter != nil && metricSnapshotWriter.Running()
}

// Preserve all bits of signed counters, including negative "unknown" sentinels.
func signedMetricBits(v int64) uint64 { return uint64(v) } // #nosec G115 -- bit pattern for equality only
