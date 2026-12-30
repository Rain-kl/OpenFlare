// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/batchwriter"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	nodeAccessLogQueueSize = 10_000
	accessMaxGroups        = 512
	accessMaxBytes         = 32 << 20
	accessGroupBytes       = 8 << 20
	accessGroupsPerFlush   = 4
	accessFlushEvery       = 150 * time.Millisecond
	accessCommitBudget     = 5 * time.Second
)

var errAccessBufferFull = errors.New("access delivery buffer at capacity")

type deliveryKey struct{ node, batch string }

type stagedDelivery struct {
	delivery logstore.AccessDelivery
	apply    accessCommit
	rows     []m.NodeAccessLog
	size     int
	since    time.Time
}

type accessCommit func(context.Context, logstore.AccessDelivery, []m.NodeAccessLog) error

// The Edge keeps the original batch until it sees a database receipt. This
// bounded, volatile buffer owns only the projected rows, including in-flight
// writes. The writer channel holds keys so a reused slice cannot pin a batch.
type accessWorker struct {
	writer      *batchwriter.Writer[deliveryKey]
	commit      accessCommit
	mu          sync.Mutex
	active      map[deliveryKey]*stagedDelivery
	rows, bytes int
	rejected    int64
	closed      bool
}

func startAccessWorker(ctx context.Context, interval time.Duration, commit accessCommit) *accessWorker {
	w := &accessWorker{active: make(map[deliveryKey]*stagedDelivery), commit: commit}
	cfg := batchwriter.Config{Name: "access_deliveries", QueueSize: accessMaxGroups, MaxBatchSize: accessGroupsPerFlush, FlushInterval: interval}
	writer, err := batchwriter.New(cfg, w.flush)
	if err != nil {
		panic(err)
	}
	w.writer = writer
	writer.Start(ctx)
	return w
}

func (w *accessWorker) pending(d logstore.AccessDelivery) (bool, error) {
	if w == nil {
		return false, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.matchLocked(d)
}

func (w *accessWorker) matchLocked(d logstore.AccessDelivery) (bool, error) {
	item := w.active[deliveryKey{d.NodeID, d.BatchID}]
	if item == nil {
		return false, nil
	}
	if item.delivery != d {
		return false, logstore.ErrDeliveryConflict
	}
	return true, nil
}

func (w *accessWorker) publish(ctx context.Context, d logstore.AccessDelivery, rows []m.NodeAccessLog) error {
	if w == nil {
		return logstore.ErrDeliveryUnavailable
	}
	return w.stage(ctx, d, rows, w.commit)
}

func (w *accessWorker) readback(ctx context.Context, d logstore.AccessDelivery, rows []m.NodeAccessLog) error {
	return w.stage(ctx, d, rows, logstore.ReconcileAccessDelivery)
}

func (w *accessWorker) stage(ctx context.Context, d logstore.AccessDelivery, rows []m.NodeAccessLog, apply accessCommit) error {
	if w == nil {
		return logstore.ErrDeliveryUnavailable
	}
	if len(rows) == 0 || len(rows) != d.ItemCount || len(rows) > logstore.MaxAccessBatchItems {
		return logstore.ErrDeliveryConflict
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// accessRows transfers a fresh projection; detach normalized strings
	// outside the admission lock so a short path cannot retain a long query.
	size := deliverySize(rows)
	optional := attachmentSize(rows)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return logstore.ErrDeliveryUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if pending, err := w.matchLocked(d); pending || err != nil {
		return err
	}
	if size > accessGroupBytes || w.bytes+size > accessMaxBytes || w.rows+len(rows) > nodeAccessLogQueueSize || len(w.active) >= accessMaxGroups {
		w.rejected++
		return errAccessBufferFull
	}
	// Never reject an otherwise admissible group for its attachments.
	if size+optional > accessGroupBytes || w.bytes+size+optional > accessMaxBytes {
		for i := range rows {
			rows[i].PendingDetail = nil
		}
	} else {
		size += optional
	}
	key := deliveryKey{d.NodeID, d.BatchID}
	if !w.writer.TryEnqueue(key) {
		return logstore.ErrDeliveryUnavailable
	}
	w.active[key] = &stagedDelivery{delivery: d, apply: apply, rows: rows, size: size, since: time.Now()}
	w.rows += len(rows)
	w.bytes += size
	return nil
}

func attachmentSize(rows []m.NodeAccessLog) int {
	size := 0
	for i := range rows {
		if p := rows[i].PendingDetail; p != nil {
			size += int(reflect.TypeFor[m.PendingRequestDetail]().Size()) + len(p.Projection)
		}
	}
	return size
}

func deliverySize(rows []m.NodeAccessLog) int {
	// Charge backing capacities, variable data and optional event scalars.
	// Group metadata is independently bounded by accessMaxGroups.
	size := cap(rows) * int(reflect.TypeFor[m.NodeAccessLog]().Size())
	for i := range rows {
		r := &rows[i]
		size += len(r.NodeID) + len(r.RequestID) + len(r.DetailState) + len(r.HTTPMethod) + len(r.CacheReason) + len(r.SitePayloadChecksum) + len(r.ClientIPSource) + len(r.WAFAction) + len(r.WAFAudit) + len(r.Region)
		for _, field := range []*string{&r.PeerAddr, &r.RemoteAddr, &r.Host, &r.Path, &r.UserAgent, &r.CacheStatus} {
			size += len(*field)
			*field = strings.Clone(*field)
		}
		const optionalEventBytes = 13 // group ID, rule ID and primary block evidence
		size += cap(r.SecurityEvents) * (int(reflect.TypeFor[m.RequestSecurityEvent]().Size()) + optionalEventBytes)
		for j := range r.SecurityEvents {
			e := &r.SecurityEvents[j]
			size += len(e.EventID) + len(e.RequestID) + len(e.NodeID) + len(e.FlowNodeID) + len(e.Reason) + len(e.RuleLevel)
		}
	}
	return size
}

// Each immutable Edge group is a database bulk insert and the unit of
// atomic receipt. Never merge ownership or replay ambiguous external writes.
func (w *accessWorker) flush(ctx context.Context, keys []deliveryKey) error {
	var first error
	for _, key := range keys {
		w.mu.Lock()
		item := w.active[key]
		w.mu.Unlock()
		work, cancel := context.WithTimeout(ctx, accessCommitBudget)
		err := item.apply(work, item.delivery, item.rows)
		cancel()
		w.mu.Lock()
		delete(w.active, key)
		w.rows -= len(item.rows)
		w.bytes -= item.size
		w.mu.Unlock()
		if err != nil && first == nil {
			first = err
			// Database errors may include request data. Never log arguments.
			logger.WarnF(ctx, "[OpenFlare] access batch retained at edge (%T)", err)
		}
	}
	return first
}

func (w *accessWorker) Stats() batchwriter.Stats {
	if w == nil {
		return batchwriter.Stats{}
	}
	stats := w.writer.Stats()
	w.mu.Lock()
	defer w.mu.Unlock()
	stats.Depth = len(w.active)
	stats.Drops += w.rejected
	stats.MeasuresBacklog = true
	stats.BufferedBytes = w.bytes
	for _, item := range w.active {
		stats.OldestMS = max(stats.OldestMS, time.Since(item.since).Milliseconds())
	}
	return stats
}

func (w *accessWorker) stop(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	return w.writer.Stop(ctx)
}
