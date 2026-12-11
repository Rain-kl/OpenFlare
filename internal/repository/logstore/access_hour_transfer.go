// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// AccessHourTransfer reconciles the retained hours of two frozen stores. Each
// store owns its native stream; imported snapshots are never additive deltas.
type AccessHourTransfer struct {
	src, dst     hourBackend
	srcID, dstID string
	floor        int64
	proof        [32]byte
}

// PrepareAccessHourTransfer checks both stores without writing and records the expected merged snapshot.
func PrepareAccessHourTransfer(ctx context.Context, src, dst *Store, now time.Time) (*AccessHourTransfer, error) {
	a, ok := src.AccessLogs.(hourBackend)
	if !ok {
		return nil, errors.New("source has no access-hour storage")
	}
	b, ok := dst.AccessLogs.(hourBackend)
	if !ok {
		return nil, errors.New("destination has no access-hour storage")
	}
	t := &AccessHourTransfer{src: a, dst: b, floor: retainedHour(now)}
	e := withHourMigration(ctx, func(ctx context.Context) error {
		var e error
		t.srcID, e = identifyHourStore(ctx, a)
		if e != nil {
			return e
		}
		t.dstID, e = identifyHourStore(ctx, b)
		if e != nil {
			return e
		}
		if t.srcID == t.dstID {
			return errors.New("source and destination share an access-hour identity; cloned stores cannot be reconciled automatically")
		}
		t.proof, e = t.walk(ctx, hourPreflight)
		return e
	})
	if e != nil {
		return nil, e
	}
	return t, nil
}

// Apply rechecks the frozen inputs and upserts outstanding contributions. It is safe to retry.
func (t *AccessHourTransfer) Apply(ctx context.Context) error {
	return withHourMigration(ctx, func(ctx context.Context) error {
		if e := t.checkIdentities(ctx); e != nil {
			return e
		}
		p, e := t.walk(ctx, hourPreflight)
		if e != nil {
			return e
		}
		if p != t.proof {
			return errors.New("retained access-hour inputs changed since preflight; prepare transfer again")
		}
		_, e = t.walk(ctx, hourApply)
		return e
	})
}

// Verify checks that the destination retained the complete snapshot recorded during preflight.
func (t *AccessHourTransfer) Verify(ctx context.Context) error {
	return withHourMigration(ctx, func(ctx context.Context) error {
		if e := t.checkIdentities(ctx); e != nil {
			return e
		}
		p, e := t.walk(ctx, hourVerify)
		if e == nil && p != t.proof {
			return errors.New("retained access-hour snapshot changed after copy")
		}
		return e
	})
}
func (t *AccessHourTransfer) checkIdentities(ctx context.Context) error {
	for _, v := range []struct {
		b  hourBackend
		id string
	}{{t.src, t.srcID}, {t.dst, t.dstID}} {
		s, e := identifyHourStore(ctx, v.b)
		if e != nil {
			return e
		}
		if s != v.id {
			return errors.New("access-hour database identity changed since preflight")
		}
	}
	return nil
}

const hourPageSize = 512
const maxHourContributors = 256

type hourMode int

const (
	hourPreflight hourMode = iota
	hourApply
	hourVerify
)

type hourCursor struct {
	b     hourBackend
	floor int64
	last  *hourPart
	page  []hourPart
	done  bool
}

func cmpKey(a, b hourKey) int {
	return cmp.Or(cmp.Compare(a.Sec, b.Sec), cmp.Compare(a.Node, b.Node), cmp.Compare(a.Host, b.Host))
}
func cmpPart(a, b hourPart) int {
	return cmp.Or(cmpKey(a.hourKey, b.hourKey), cmp.Compare(a.Origin, b.Origin))
}
func (c *hourCursor) peek(ctx context.Context) (part *hourPart, err error) {
	if len(c.page) > 0 {
		return &c.page[0], nil
	}
	if c.done {
		return nil, nil
	}
	args := []any{c.floor}
	q := "SELECT hour_sec,node_id,host,origin," + hourFields + " FROM of_access_hour_contributions WHERE hour_sec>=?"
	if c.last != nil {
		q += " AND (hour_sec,node_id,host,origin)>(?,?,?,?)"
		args = append(args, c.last.Sec, c.last.Node, c.last.Host, c.last.Origin)
	}
	// Detect duplicate keys even at the page boundary by reading an extra row.
	q += " ORDER BY hour_sec,node_id,host,origin LIMIT 513" + c.b.hourSettings()
	rs, e := c.b.hourQuery(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	defer closeHourResource(rs, &err)
	last := c.last
	rows := make([]hourPart, 0, hourPageSize+1)
	for rs.Next() {
		var p hourPart
		v := []any{&p.Sec, &p.Node, &p.Host, &p.Origin}
		for i := range p.Counters {
			v = append(v, &p.Counters[i])
		}
		if e := rs.Scan(v...); e != nil {
			return nil, e
		}
		if !p.valid() || !utf8.ValidString(p.Node) || !utf8.ValidString(p.Host) || strings.ContainsRune(p.Node, 0) || strings.ContainsRune(p.Host, 0) || (last != nil && cmpPart(*last, p) >= 0) {
			return nil, errors.New("invalid or duplicate access-hour contribution")
		}
		rows = append(rows, p)
		last = &rows[len(rows)-1]
	}
	if e := rs.Err(); e != nil {
		return nil, e
	}
	if len(rows) > hourPageSize {
		rows = rows[:hourPageSize]
	} else {
		c.done = true
	}
	c.page = rows
	if len(rows) == 0 {
		return nil, nil
	}
	c.last = &rows[len(rows)-1]
	return &c.page[0], nil
}
func (c *hourCursor) take(ctx context.Context, k hourKey, h hash.Hash, side byte) (map[string]hourPart, error) {
	result := make(map[string]hourPart)
	for {
		r, e := c.peek(ctx)
		if e != nil {
			return nil, e
		}
		if r == nil || k != r.hourKey {
			return result, nil
		}
		if len(result) >= maxHourContributors {
			return nil, errors.New("access hour has too many independent sources")
		}
		if h != nil {
			if err := hashHour(h, side, *r); err != nil {
				return nil, err
			}
		}
		result[r.Origin] = *r
		c.page = c.page[1:]
	}
}
func hashHour(h hash.Hash, side byte, p hourPart) error {
	h.Write([]byte{side})
	var buf [8]byte
	add := func(x int64) error {
		if x < 0 {
			return errors.New("negative access-hour proof value")
		}
		binary.BigEndian.PutUint64(buf[:], uint64(x))
		h.Write(buf[:])
		return nil
	}
	if err := add(p.Sec); err != nil {
		return err
	}
	for _, s := range []string{p.Node, p.Host, p.Origin} {
		if err := add(int64(len(s))); err != nil {
			return err
		}
		h.Write([]byte(s))
	}
	for _, x := range p.Counters {
		if err := add(x); err != nil {
			return err
		}
	}
	return nil
}
func dominates(a, b hourPart) bool {
	if delta(a) != delta(b) {
		return false
	}
	var d [4]int64
	for i := range d {
		d[i] = a.Counters[i] - b.Counters[i]
	}
	return validCounters(d)
}

// preferHourSnapshot decides which version of an origin's existing snapshot
// is authoritative. A destination may preserve a newer imported stream, but
// neither endpoint's own native stream may regress or be replaced by its peer.
func preferHourSnapshot(s, d hourPart, srcID, dstID string) (bool, error) {
	if s.Counters == d.Counters {
		return false, nil
	}
	if dominates(d, s) {
		if s.Origin == srcID {
			return false, errors.New("source native hour regressed against known snapshot")
		}
		return false, nil
	}
	if !dominates(s, d) || s.Origin == dstID {
		return false, errors.New("conflicting access-hour origin snapshots")
	}
	return true, nil
}
func reconcileHour(src, dst map[string]hourPart, srcID, dstID string) ([]hourPart, error) {
	// Traverse bounded per-hour sets; unknown independent historical buckets may
	// describe the same requests. Equality of counters is not identity evidence.
	var changed []hourPart
	for id, s := range src {
		if d, ok := dst[id]; ok {
			useSource, err := preferHourSnapshot(s, d, srcID, dstID)
			if err != nil {
				return nil, err
			}
			if !useSource {
				continue
			}
		} else if id == dstID {
			return nil, errors.New("native destination has lost a retained hour")
		} else if len(dst) >= maxHourContributors {
			return nil, errors.New("combined access hour has too many independent sources")
		}
		changed = append(changed, s)
		dst[id] = s
	}
	if _, has := dst[srcID]; has {
		if _, source := src[srcID]; !source {
			return nil, errors.New("source native access-hour stream missing against known snapshot")
		}
	}
	old := 0
	var total [4]int64
	for _, p := range dst {
		if delta(p)[0] > 0 {
			old++
		}
		for i := range total {
			if total[i] > math.MaxInt64-p.Counters[i] {
				return nil, errors.New("combined access hour exceeds portable signed range")
			}
			total[i] += p.Counters[i]
		}
	}
	if old > 1 {
		return nil, errors.New("overlapping legacy access hours have no common provenance")
	}
	return changed, nil
}

// nextHourKey chooses the first key from the two sorted cursors without
// consuming either page. A nil key means that both cursors are exhausted.
func nextHourKey(ctx context.Context, a, b *hourCursor) (*hourKey, error) {
	l, err := a.peek(ctx)
	if err != nil {
		return nil, err
	}
	r, err := b.peek(ctx)
	if err != nil {
		return nil, err
	}
	if l == nil {
		if r == nil {
			return nil, nil
		}
		return &r.hourKey, nil
	}
	if r != nil && cmpKey(r.hourKey, l.hourKey) < 0 {
		return &r.hourKey, nil
	}
	return &l.hourKey, nil
}

func (t *AccessHourTransfer) walk(ctx context.Context, mode hourMode) (out [32]byte, err error) {
	a := hourCursor{b: t.src, floor: t.floor}
	b := hourCursor{b: t.dst, floor: t.floor}
	var h hash.Hash
	if mode != hourApply {
		h = sha256.New()
	}
	var writes []hourPart
	for {
		k, e := nextHourKey(ctx, &a, &b)
		if e != nil {
			return out, e
		}
		if k == nil {
			break
		}
		lp, e := a.take(ctx, *k, h, 0)
		if e != nil {
			return out, e
		}
		rp, e := b.take(ctx, *k, nil, 1)
		if e != nil {
			return out, e
		}
		changes, e := reconcileHour(lp, rp, t.srcID, t.dstID)
		if e != nil {
			return out, e
		}
		if h != nil {
			for _, id := range slices.Sorted(maps.Keys(rp)) {
				if err := hashHour(h, 1, rp[id]); err != nil {
					return out, err
				}
			}
		}
		if mode == hourVerify && len(changes) > 0 {
			return out, errors.New("destination has not retained all source hours")
		}
		if mode == hourApply {
			writes = append(writes, changes...)
			if len(writes) >= hourPageSize {
				if e := t.dst.putCarry(ctx, writes); e != nil {
					return out, e
				}
				writes = writes[:0]
			}
		}
	}
	if len(writes) > 0 {
		if e := t.dst.putCarry(ctx, writes); e != nil {
			return out, e
		}
	}
	if h != nil {
		copy(out[:], h.Sum(nil))
	}
	return out, nil
}
