// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm/clause"
)

const (
	accessReceiptKey = "node_id=? AND batch_id=?"
	// MaxAccessBatchItems matches one immutable batch in the Edge spool.
	MaxAccessBatchItems = 256
	accessReplayWindow  = 7 * 24 * time.Hour
	receiptRetention    = accessReplayWindow + 24*time.Hour
	accessMaxClockSkew  = 5 * time.Minute
)

var (
	deliveryID     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	deliveryDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// ErrDeliveryConflict rejects a reused identity with different evidence.
	ErrDeliveryConflict = errors.New("access batch identity conflicts with stored receipt")
	// ErrDeliveryExpired prevents late replay after receipt cleanup.
	ErrDeliveryExpired = errors.New("access batch outside allowed replay window")
	// ErrDeliveryUnavailable keeps a producer from treating a missing writer as success.
	ErrDeliveryUnavailable = errors.New("access delivery worker unavailable")
)

// AccessDelivery identifies the original, pre-enrichment Edge payload. The
// controller supplies the authenticated node ID and computes the digest.
type AccessDelivery struct {
	NodeID    string
	BatchID   string
	Digest    string
	IssuedAt  int64
	ItemCount int
}

// Physical identity matters on recovery: another empty database at the
// same address cannot prove that the original write is missing.
type accessReservation struct {
	Origin     string   `json:"origin"`
	IDs        []uint64 `json:"ids"`
	Projection string   `json:"projection,omitempty"`
}

// The Edge digest covers the wire, not the server's site and location
// enrichment. Bind the ordered projection too. Hash one row at a time so a
// large group needs no second batch-sized serialization buffer.
func accessProjection(rows []m.NodeAccessLog) (string, error) {
	h := sha256.New()
	enc := json.NewEncoder(h)
	enc.SetEscapeHTML(false)
	for i := range rows {
		if err := enc.Encode(&rows[i]); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// A non-null manifest is an unresolved external write. A committed receipt
// contains no raw IDs, request payloads or identifying HTTP attributes.
type accessReceipt struct {
	AccessDelivery `gorm:"embedded"`
	PendingIDs     *string
}

func (accessReceipt) TableName() string { return "w_access_delivery_receipts" }

func (d AccessDelivery) validate() error {
	const nodeIDLimit = 64
	if !deliveryID.MatchString(d.BatchID) || d.BatchID == "00000000000000000000000000000000" || !deliveryDigest.MatchString(d.Digest) {
		return ErrDeliveryConflict
	}
	if d.NodeID == "" || len(d.NodeID) > nodeIDLimit || d.ItemCount <= 0 || d.ItemCount > MaxAccessBatchItems {
		return ErrDeliveryConflict
	}
	return nil
}

func (d AccessDelivery) fresh(now time.Time) bool {
	return d.IssuedAt >= now.Add(-accessReplayWindow).Unix() && d.IssuedAt <= now.Add(accessMaxClockSkew).Unix()
}

// AccessDeliveryCommitted uses primary reads, never a replica or queue ACK.
// Old receipts can still be returned during the final day of retention, but
// expiration of that receipt cannot re-open the batch for insertion.
func AccessDeliveryCommitted(ctx context.Context, d AccessDelivery) (bool, error) {
	if db.InTx(ctx) {
		return false, errors.New("access delivery receipt requires a committed read")
	}
	if err := d.validate(); err != nil {
		return false, err
	}
	if !db.Available(ctx) {
		return false, db.ErrDatabaseNotInitialized
	}
	return deliveryStatus(db.WithPrimaryReads(ctx), d)
}

func deliveryStatus(ctx context.Context, d AccessDelivery) (bool, error) {
	var receipt accessReceipt
	lookup := db.DB(ctx).Where(accessReceiptKey, d.NodeID, d.BatchID).Limit(1).Find(&receipt)
	if lookup.Error != nil {
		return false, lookup.Error
	}
	if lookup.RowsAffected == 0 {
		if !d.fresh(time.Now()) {
			return false, ErrDeliveryExpired
		}
		return false, nil
	}
	return receipt.matches(d)
}

func requireCommitted(ctx context.Context, d AccessDelivery) error {
	committed, err := deliveryStatus(ctx, d)
	if err == nil && !committed {
		return ErrRequestCommitUnknown
	}
	return err
}

func (r accessReceipt) matches(d AccessDelivery) (bool, error) {
	if r.AccessDelivery != d {
		return false, ErrDeliveryConflict
	}
	if r.PendingIDs != nil {
		return false, ErrRequestCommitUnknown
	}
	return true, nil
}

func pruneAccessReceipts(ctx context.Context, now time.Time) error {
	return db.DB(ctx).Where("pending_ids IS NULL AND issued_at < ?", now.Add(-receiptRetention).Unix()).Delete(&accessReceipt{}).Error
}

// SubmitAccessDelivery returns true only for an existing committed receipt.
// Run enrichment after that check: a lost ACK must not reclassify an old site
// against today's configuration or emit a second network quality sample.
// For an unresolved reservation the builder must suppress side effects;
// only the readback hook can run, never the normal insert path.
func SubmitAccessDelivery(ctx context.Context, d AccessDelivery, build func(readback bool) ([]*model.OpenFlareAccessLog, error)) (bool, error) {
	hooks := currentAccessLogHooks()
	if hooks.PendingAccessDelivery != nil {
		if pending, err := hooks.PendingAccessDelivery(d); pending || err != nil {
			return false, err
		}
	}
	committed, err := AccessDeliveryCommitted(ctx, d)
	readback := errors.Is(err, ErrRequestCommitUnknown)
	if committed || (err != nil && !readback) {
		return committed, err
	}
	publish := hooks.QueueAccessDelivery
	if readback {
		if hooks.QueueAccessReadback == nil || !d.fresh(time.Now()) {
			return false, ErrRequestCommitUnknown
		}
		publish = hooks.QueueAccessReadback
	}
	if publish == nil {
		return false, ErrDeliveryUnavailable
	}
	records, err := build(readback)
	if err != nil {
		return false, err
	}
	rows := AccessRows(records)
	if err := d.checkRows(rows); err != nil {
		return false, err
	}
	return false, publish(ctx, d, rows)
}

func (d AccessDelivery) checkRows(rows []m.NodeAccessLog) error {
	if len(rows) != d.ItemCount {
		return ErrDeliveryConflict
	}
	for i := range rows {
		if rows[i].NodeID != d.NodeID {
			return ErrDeliveryConflict
		}
	}
	return nil
}

// CommitAccessDelivery must be called outside a transaction. Relational writes
// commit the unique receipt, requests, evidence and hours together. An external
// write starts only after the primary has durably recorded its raw identity.
func CommitAccessDelivery(ctx context.Context, d AccessDelivery, rows []m.NodeAccessLog) error {
	if db.InTx(ctx) {
		return errors.New("access delivery requires its own commit boundary")
	}
	if err := d.validate(); err != nil {
		return err
	}
	if err := d.checkRows(rows); err != nil {
		return err
	}
	details := detachDetails(rows)
	var external *string
	var inserted bool
	var backend string
	err := WriteActive(ctx, func(ctx context.Context, st *Store) error {
		if !d.fresh(time.Now()) {
			return requireCommitted(ctx, d)
		}
		name, err := st.Status.ActiveDatabase(ctx)
		if err != nil {
			return err
		}
		backend = name
		receipt, err := prepareAccessReceipt(ctx, st, d, rows, backend)
		if err != nil {
			return err
		}
		conn := db.DB(ctx)
		insert := conn.Clauses(clause.OnConflict{DoNothing: true}).Create(&receipt)
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected == 0 {
			if receipt.PendingIDs == nil {
				return requireCommitted(ctx, d)
			}
			return reconcileReservedAccess(ctx, st, d, rows)
		}
		external = receipt.PendingIDs
		if external != nil {
			return nil
		}
		inserted = true
		return st.AccessLogs.BatchInsertNodeAccessLogs(ctx, rows)
	})
	if err == nil && external != nil {
		inserted, err = commitReservedAccess(ctx, d, rows, *external)
	}
	if err == nil && inserted {
		currentAccessLogHooks().CommittedRequests.offer(rows)
		if len(details) > 0 {
			persistOptionalDetails(ctx, d, backend, rows, details)
		}
	}
	return err
}

func prepareAccessReceipt(ctx context.Context, st *Store, d AccessDelivery, rows []m.NodeAccessLog, name string) (accessReceipt, error) {
	r := accessReceipt{AccessDelivery: d}
	if name != dbNameClickHouse {
		return r, nil
	}
	ids := make([]uint64, len(rows))
	for i := range rows {
		if rows[i].ID == 0 {
			rows[i].ID = idgen.NextUint64ID()
		}
		ids[i] = rows[i].ID
	}
	if _, err := validatedEventCount(rows); err != nil {
		return r, err
	}
	ch, ok := st.AccessLogs.(*clickhouseLogStore)
	if !ok {
		return r, ErrDeliveryUnavailable
	}
	origin, err := identifyHourStore(ctx, ch)
	if err != nil {
		return r, err
	}
	projection, err := accessProjection(rows)
	if err != nil {
		return r, err
	}
	encoded, err := json.Marshal(accessReservation{Origin: origin, IDs: ids, Projection: projection})
	if err != nil {
		return r, err
	}
	manifest := string(encoded)
	r.PendingIDs = &manifest
	return r, nil
}

func commitReservedAccess(ctx context.Context, d AccessDelivery, rows []m.NodeAccessLog, manifest string) (bool, error) {
	var inserted bool
	err := WriteActive(ctx, func(ctx context.Context, st *Store) error {
		name, err := st.Status.ActiveDatabase(ctx)
		if err != nil {
			return err
		}
		if name != dbNameClickHouse {
			return ErrRequestCommitUnknown
		}
		return resolveAccessReceipt(ctx, d, manifest, func() error {
			inserted = true
			// This receipt holds SQLite's only connection. Don't wait for a
			// second batching window in ClickHouse while other callers queue.
			if db.DB(ctx).Name() == dbNameSQLite {
				ctx = chSyncInsert(ctx)
			}
			return st.AccessLogs.BatchInsertNodeAccessLogs(ctx, rows)
		})
	})
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrRequestCommitUnknown, err)
	}
	return inserted, nil
}

// WriteActive fences cutover. Lock the receipt as well so a redelivered
// message cannot examine an in-flight write or use a different reservation.
func resolveAccessReceipt(ctx context.Context, d AccessDelivery, manifest string, finish func() error) error {
	return withAccessReservation(ctx, d, func(stored string) error {
		if stored != manifest {
			return ErrRequestCommitUnknown
		}
		return finish()
	})
}

// A receipt can become committed between admission and a worker retry. Read
// the reservation again under lock and never recreate a missing reservation.
func withAccessReservation(ctx context.Context, d AccessDelivery, finish func(string) error) error {
	conn := db.DB(ctx)
	var reserved accessReceipt
	if err := conn.Clauses(clause.Locking{Strength: "UPDATE"}).Where(accessReceiptKey, d.NodeID, d.BatchID).Take(&reserved).Error; err != nil {
		return err
	}
	if reserved.AccessDelivery != d {
		return ErrDeliveryConflict
	}
	if reserved.PendingIDs == nil {
		return nil
	}
	manifest := *reserved.PendingIDs
	if err := finish(manifest); err != nil {
		return errors.Join(ErrRequestCommitUnknown, err)
	}
	release := conn.Model(&accessReceipt{}).Where("node_id=? AND batch_id=? AND pending_ids=?", d.NodeID, d.BatchID, manifest).Update("pending_ids", nil)
	if release.Error != nil {
		return release.Error
	}
	if release.RowsAffected != 1 {
		return ErrDeliveryConflict
	}
	return nil
}
