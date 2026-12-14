// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// Fences and acknowledgements are not evidence. Preserve the maximum durable
// version of identical data; a different payload at a logical key is rejected.
type capacityCopyRow struct {
	Kind      string
	Node      string
	Clock, ID int64
	Values    []int64
	CPU       float64
	Fact      *m.CapacityHour
	Revision  int64
}

func (r capacityCopyRow) key() (string, error) {
	if r.Node == "" || !utf8.ValidString(r.Node) || strings.ContainsRune(r.Node, 0) || r.Clock < 0 || r.Revision < 0 {
		return "", errors.New("invalid capacity transfer identity")
	}
	// Natural samples share the same clock and zero ID across distinct
	// observations. Use the same identity as the durable sample table.
	if r.Kind == "s" && r.ID == 0 {
		b, e := json.Marshal([]any{r.Clock, r.ID, r.CPU, r.Values})
		return r.Node + "\x00" + string(b), e
	}
	b, e := json.Marshal([2]int64{r.Clock, r.ID})
	return r.Node + "\x00" + string(b), e
}

type capacityCutoverStore interface {
	ObservabilityStore
	putCapacityFacts(context.Context, []m.CapacityHour, bool) error
	capacityQuery(context.Context, string, ...any) (capacityWindowRows, error)
	putCapacityEvidence(context.Context, string, [][]any) error
}

func (s *gormLogStore) capacityQuery(ctx context.Context, q string, args ...any) (capacityWindowRows, error) {
	return s.db.WithContext(ctx).Raw(q, args...).Rows()
}
func (s *clickhouseLogStore) capacityQuery(ctx context.Context, q string, args ...any) (capacityWindowRows, error) {
	c, e := chConn()
	if e != nil {
		return nil, e
	}
	return c.Query(ctx, q+chExactReadSettings, args...)
}

const transferSamples = "of_node_capacity_samples"
const transferBoundaries = "of_node_capacity_boundaries"

func evidenceColumns(kind string) (string, string) {
	if kind == "s" {
		return transferSamples, pendingCapacitySignature + ",published_revision"
	}
	return transferBoundaries, capacityAnchorColumns
}
func (s *gormLogStore) putCapacityEvidence(ctx context.Context, kind string, rows [][]any) error {
	if len(rows) == 0 {
		return nil
	}
	if e := s.ensureWritable(ctx); e != nil {
		return e
	}
	table, cols := evidenceColumns(kind)
	bind := "(" + strings.TrimSuffix(strings.Repeat("?,", len(rows[0])), ",") + ")"
	q := "INSERT INTO " + table + " (" + cols + ") VALUES " + strings.TrimSuffix(strings.Repeat(bind+",", len(rows)), ",")
	if kind == "s" {
		q += " ON CONFLICT (" + pendingCapacitySignature + ") DO UPDATE SET published_revision=excluded.published_revision WHERE " + table + ".published_revision<excluded.published_revision"
	} else {
		q += " ON CONFLICT DO NOTHING"
	}
	args := make([]any, 0, len(rows)*len(rows[0]))
	for _, r := range rows {
		args = append(args, r...)
	}
	return s.db.WithContext(ctx).Exec(q, args...).Error
}
func (s *clickhouseLogStore) putCapacityEvidence(ctx context.Context, kind string, rows [][]any) error {
	table, cols := evidenceColumns(kind)
	return chBatchInsert(ctx, s, "INSERT INTO "+table+" ("+cols+")", len(rows), func(b driver.Batch, _ time.Time) error {
		for _, r := range rows {
			if e := b.Append(r...); e != nil {
				return e
			}
		}
		return nil
	})
}
func capacityFloor(ctx context.Context, s capacityCutoverStore) (int64, error) {
	rs, e := s.capacityQuery(ctx, "SELECT "+capacityFloorSQL)
	if e != nil {
		return 0, e
	}
	defer func() { _ = rs.Close() }()
	if !rs.Next() {
		return 0, errors.Join(rs.Err(), errors.New("missing capacity retention query result"))
	}
	var floor int64
	if e = rs.Scan(&floor); e != nil {
		return 0, e
	}
	return floor, rs.Err()
}

const chFinal = " FINAL"
const capacityCounterCount = 6 // RAM used and total, RX, TX, disk reads and writes
const capacityTransferBatch = 64

// The caller holds the migration freeze throughout. Stream logical evidence
// to the staging index; do not use raw storage IDs for natural observations.
func walkCapacityCopy(ctx context.Context, s capacityCutoverStore, floor int64, coveredOnly bool, visit func(capacityCopyRow) error) error {
	if err := walkCapacityFacts(ctx, s, floor, coveredOnly, visit); err != nil {
		return err
	}
	table := transferSamples
	if _, ok := s.(*clickhouseLogStore); ok {
		table += chFinal
	}
	// Group identical physical versions, but keep conflicting payloads separate
	// so that the unique logical key in the spool rejects ambiguous evidence.
	q := "SELECT " + pendingCapacitySignature + ",max(published_revision) FROM " + table + " WHERE sample_ms>=?"
	if coveredOnly {
		q += " AND published_revision=1"
	}
	q += " GROUP BY " + pendingCapacitySignature
	e := func() error {
		rs, e := s.capacityQuery(ctx, q, floor*millisPerSecond)
		if e != nil {
			return e
		}
		defer func() { _ = rs.Close() }()
		for rs.Next() {
			var r capacityCopyRow
			v := make([]int64, capacityCounterCount)
			if e := rs.Scan(&r.Node, &r.Clock, &r.ID, &r.CPU, &v[0], &v[1], &v[2], &v[3], &v[4], &v[5], &r.Revision); e != nil {
				return e
			}
			if r.ID < 0 || math.IsNaN(r.CPU) || math.IsInf(r.CPU, 0) {
				return errors.New("invalid capacity sample for transfer")
			}
			r.Kind = "s"
			r.Values = v
			if r.CPU == 0 {
				r.CPU = 0
			}
			if e := visit(r); e != nil {
				return e
			}
		}
		return rs.Err()
	}()
	if e != nil || coveredOnly {
		return e
	}
	// Materialize the normalized predecessor at the common cutoff. This handles
	// two databases last pruned on different days without copying expired IDs.
	return walkCapacityAnchors(ctx, floor, func(a ...any) (capacityWindowRows, error) { return s.capacityQuery(ctx, capacityAnchorsSQL, a...) }, func(anchors []capacityAnchor) error {
		for _, a := range anchors {
			if e := visit(capacityCopyRow{Kind: "a", Node: a.Node, Clock: a.Hour, Values: []int64{a.Rx, a.Tx, a.Read, a.Write}}); e != nil {
				return e
			}
		}
		return nil
	})
}

// A raw row that would create previously unseen input on import must be
// rejected during preflight, not discovered after a destination clear.
func checkRawCapacityCoverage(ctx context.Context, s capacityCutoverStore, tx *sql.Tx, floor int64) error {
	rs, e := s.capacityQuery(ctx, "SELECT "+pendingCapacitySignature+" FROM of_node_capacity_raw_input_projection WHERE sample_ms>=?", floor*millisPerSecond)
	if e != nil {
		return e
	}
	defer func() { _ = rs.Close() }()
	lookup, e := tx.PrepareContext(ctx, "SELECT payload FROM evidence WHERE kind='s' AND k=?")
	if e != nil {
		return e
	}
	defer func() { _ = lookup.Close() }()
	for rs.Next() {
		var r capacityCopyRow
		v := make([]int64, capacityCounterCount)
		if e := rs.Scan(&r.Node, &r.Clock, &r.ID, &r.CPU, &v[0], &v[1], &v[2], &v[3], &v[4], &v[5]); e != nil {
			return e
		}
		r.Kind = "s"
		r.Values = v
		if r.CPU == 0 {
			r.CPU = 0
		}
		k, e := r.key()
		if e != nil {
			return e
		}
		want, e := json.Marshal(r)
		if e != nil {
			return e
		}
		var got []byte
		if e := lookup.QueryRowContext(ctx, k).Scan(&got); errors.Is(e, sql.ErrNoRows) {
			return errors.New("raw capacity projection missing from retained evidence; destination unchanged")
		} else if e != nil {
			return e
		}
		if !bytes.Equal(want, got) {
			return errors.New("raw capacity projection differs from retained evidence; destination unchanged")
		}
	}
	return rs.Err()
}

// FrozenCapacityTransfer holds the checked union of both stores on temporary disk.
type FrozenCapacityTransfer struct {
	dst   capacityCutoverStore
	spool *sql.DB
	dir   string
	floor int64
	now   time.Time
}

// Close removes the temporary migration index.
func (p *FrozenCapacityTransfer) Close() error {
	if p.spool == nil {
		return nil
	}
	e := p.spool.Close()
	p.spool = nil
	return errors.Join(e, os.RemoveAll(p.dir))
}

// PrepareFrozenCapacityTransfer stages the union before the first destination
// delete. The caller must keep both stores frozen until verification finishes.
func PrepareFrozenCapacityTransfer(ctx context.Context, src, dst *Store, now time.Time) (_ *FrozenCapacityTransfer, err error) {
	a, ok := src.Observability.(capacityCutoverStore)
	if !ok {
		return nil, errors.New("unsupported capacity source store")
	}
	b, ok := dst.Observability.(capacityCutoverStore)
	if !ok {
		return nil, errors.New("unsupported capacity destination store")
	}
	floor, err := retainCapacityFrom(now)
	if err != nil {
		return nil, err
	}
	for _, st := range []capacityCutoverStore{a, b} {
		f, e := capacityFloor(ctx, st)
		if e != nil {
			return nil, e
		}
		if f > floor {
			return nil, errors.New("capacity retention is ahead of switch time")
		}
	}
	dir, err := os.MkdirTemp("", "openflare-capacity-")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "history.db"))
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	p := &FrozenCapacityTransfer{dst: b, spool: db, dir: dir, floor: floor, now: now}
	defer func() {
		if err != nil {
			err = errors.Join(err, p.Close())
		}
	}()
	db.SetMaxOpenConns(1)
	// 4 GiB per operation. Failure to stage the entire scope aborts before the
	// destination is cleared. Data stays on the controller's private temporary disk.
	if _, err = db.ExecContext(ctx, "PRAGMA max_page_count=1048576; CREATE TABLE evidence(kind TEXT,k TEXT,node TEXT NOT NULL,hour INTEGER NOT NULL,origin INTEGER NOT NULL,payload BLOB,revision INTEGER NOT NULL,seen INTEGER NOT NULL DEFAULT 0,ack INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(kind,k)) WITHOUT ROWID; CREATE TABLE reports(k TEXT, side INTEGER, item BLOB, revision INTEGER,PRIMARY KEY(k,side)) WITHOUT ROWID; CREATE INDEX capacity_node ON evidence(node,kind,origin,hour)"); err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = stageCapacityHistory(ctx, tx, a, b, floor); err != nil {
		return nil, err
	}
	if err = verifyCapacityHistory(ctx, tx, a, b, floor); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return p, nil
}

// ApplyAndVerify imports the retained timeline and reconciles the destination.
func (p *FrozenCapacityTransfer) ApplyAndVerify(ctx context.Context) error {
	if p.spool == nil {
		return errors.New("capacity transfer already closed")
	}
	// A raw replay may legitimately add a revision-zero signature. It must not
	// introduce a new "already included by the old MV" claim after preflight.
	if e := p.checkBeforeReplayApply(ctx); e != nil {
		return e
	}
	// Apply absolute rows to capacity tables, which are NOT cleared in the raw
	// migration path. Both source- and destination-only history are preserved.
	if e := p.dst.PruneFrozenCapacityAt(ctx, p.now); e != nil {
		return e
	}
	for _, kind := range []string{"b", "f", "a", "s"} {
		e := p.applyKind(ctx, kind)
		if e != nil {
			return e
		}
	}
	tx, e := p.spool.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	if _, e = tx.ExecContext(ctx, "UPDATE evidence SET seen=0"); e != nil {
		return e
	}
	stmt, e := tx.PrepareContext(ctx, "UPDATE evidence SET seen=1 WHERE kind=? AND k=? AND payload=? AND revision=?")
	if e != nil {
		return e
	}
	defer func() { _ = stmt.Close() }()
	if e = walkCapacityCopy(ctx, p.dst, p.floor, false, func(r capacityCopyRow) error {
		k, e := r.key()
		if e != nil {
			return e
		}
		rev := r.Revision
		r.Revision = 0
		raw, e := json.Marshal(r)
		if e != nil {
			return e
		}
		rs, e := stmt.ExecContext(ctx, r.Kind, k, raw, rev)
		if e != nil {
			return e
		}
		n, e := rs.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return errors.New("capacity destination contains unexpected evidence")
		}
		return nil
	}); e != nil {
		return e
	}
	var missing int64
	if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM evidence WHERE seen=0").Scan(&missing); e != nil {
		return e
	}
	if missing != 0 {
		return fmt.Errorf("capacity destination missing %d staged rows", missing)
	}
	return tx.Commit()
}

func walkCapacityFacts(ctx context.Context, s capacityCutoverStore, floor int64, coveredOnly bool, visit func(capacityCopyRow) error) error {
	for _, entry := range []struct {
		kind string
		read capacityPageReader
	}{{"f", s.ListCapacityFacts}, {"b", s.ListLegacyCapacityFacts}} {
		if coveredOnly && entry.kind != "b" {
			continue
		}
		for f, e := range capacityPages(ctx, floor, entry.read) {
			if e != nil {
				return e
			}
			rev := f.Revision
			f.Revision = 0
			if e = visit(capacityCopyRow{Kind: entry.kind, Node: f.NodeID, Clock: f.Hour, Fact: &f, Revision: rev}); e != nil {
				return e
			}
		}
	}
	return nil
}

func stageCapacityHistory(ctx context.Context, tx *sql.Tx, a, b capacityCutoverStore, floor int64) error {
	insert, err := tx.PrepareContext(ctx, "INSERT INTO evidence(kind,k,node,hour,origin,payload,revision,ack) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(kind,k) DO UPDATE SET origin=origin | excluded.origin,ack=ack | excluded.ack,revision=max(revision,excluded.revision) WHERE payload=excluded.payload AND (excluded.kind<>'s' OR revision=0 OR excluded.revision=0 OR (revision=1)=(excluded.revision=1))")
	if err != nil {
		return err
	}
	defer func() { _ = insert.Close() }()
	for n, st := range []capacityCutoverStore{a, b} {
		err = walkCapacityCopy(ctx, st, floor, false, func(r capacityCopyRow) error {
			k, e := r.key()
			if e != nil {
				return e
			}
			rev := r.Revision
			r.Revision = 0
			raw, e := json.Marshal(r)
			if e != nil {
				return e
			}
			hour := r.Clock
			if r.Kind == "s" {
				hour = r.Clock / 3600000 * 3600
			}
			if r.Kind == "f" {
				_, e := tx.ExecContext(ctx, "INSERT INTO reports(k,side,item,revision) VALUES(?,?,?,?)", k, n, raw, rev)
				return e
			}
			ack := 0
			if rev > 0 {
				ack = 1 << n
			}
			res, e := insert.ExecContext(ctx, r.Kind, k, r.Node, hour, 1<<n, raw, rev, ack)
			if e != nil {
				return e
			}
			n, e := res.RowsAffected()
			if e != nil {
				return e
			}
			if n != 1 {
				return fmt.Errorf("conflicting frozen capacity %s at %d; destination unchanged", r.Kind, r.Clock)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func verifyCapacityHistory(ctx context.Context, tx *sql.Tx, a, b capacityCutoverStore, floor int64) error {
	// Raw replay will project these exact narrow inputs. Confirm that any
	// retained raw payload actually exists in its own store's staged evidence
	// (or is already preserved on the other side on a resumed copy).
	for _, st := range []capacityCutoverStore{a, b} {
		if err := checkRawCapacityCoverage(ctx, st, tx, floor); err != nil {
			return err
		}
	}
	// If one node has independently changed evidence on BOTH ends, combining the
	// two sorted timelines could change the predecessor of already confirmed
	// observations. Decline rather than validating two individually valid totals.
	var forks int
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT node FROM evidence GROUP BY node HAVING MAX(origin=1) AND MAX(origin=2))").Scan(&forks); err != nil {
		return err
	}
	if forks != 0 {
		return errors.New("divergent capacity timelines on both stores; destination unchanged")
	}
	if err := validateFrozenCoverage(ctx, tx); err != nil {
		return err
	}
	if err := resolveFrozenCapacityReports(ctx, tx, a, b); err != nil {
		return err
	}
	// A version-1 sample has no stand-alone semantic: it was already counted
	// in an immutable old bucket. Catch partial restores before clearing target.
	var invalid int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM (
 SELECT node,hour,max(kind='b') AS base,
 max(CASE WHEN kind='f' AND json_extract(payload,'$.Fact.SourceAlgorithm')='ch-extrema-v1' THEN 1 ELSE 0 END) AS legacy,
 max(kind='s' AND revision=1) AS covered FROM evidence GROUP BY node,hour)
 WHERE base<>legacy OR covered>base)`).Scan(&invalid); err != nil {
		return err
	}
	if invalid != 0 {
		return errors.New("incomplete historical capacity provenance; destination unchanged")
	}
	return nil
}

func (p *FrozenCapacityTransfer) applyKind(ctx context.Context, kind string) error {
	rs, e := p.spool.QueryContext(ctx, "SELECT payload,revision FROM evidence WHERE kind=? ORDER BY k", kind)
	if e != nil {
		return e
	}
	defer func() { _ = rs.Close() }()
	var facts []m.CapacityHour
	var batch [][]any
	flush := func() error {
		if len(facts) > 0 {
			e := p.dst.putCapacityFacts(ctx, facts, kind == "b")
			facts = facts[:0]
			return e
		}
		if len(batch) > 0 {
			e := p.dst.putCapacityEvidence(ctx, kind, batch)
			batch = batch[:0]
			return e
		}
		return nil
	}
	for rs.Next() {
		var raw []byte
		var rev int64
		if e := rs.Scan(&raw, &rev); e != nil {
			return e
		}
		var r capacityCopyRow
		if e := json.Unmarshal(raw, &r); e != nil {
			return e
		}
		switch kind {
		case "f", "b":
			f := r.Fact
			f.Revision = rev
			facts = append(facts, *f)
		case "s":
			args := []any{r.Node, r.Clock, r.ID, r.CPU}
			for _, v := range r.Values {
				args = append(args, v)
			}
			batch = append(batch, append(args, rev))
		case "a":
			args := []any{r.Node, r.Clock}
			for _, v := range r.Values {
				args = append(args, v)
			}
			batch = append(batch, args)
		}
		if len(facts)+len(batch) >= capacityTransferBatch {
			if e := flush(); e != nil {
				return e
			}
		}
	}
	if e := rs.Err(); e != nil {
		return e
	}
	return flush()
}
