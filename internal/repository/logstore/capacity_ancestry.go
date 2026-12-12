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
	"reflect"
	"strings"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// Compare immutable observations first. A different absolute report is not in
// itself a fork: the previously active store may just have published one extra
// observation in the same hour. Only an independently reproduced report from a
// proven strict extension may supersede a conflicting older report.
func resolveFrozenCapacityReports(ctx context.Context, tx *sql.Tx, a, b capacityCutoverStore) error {
	rs, e := tx.QueryContext(ctx, `SELECT k,max(CASE WHEN side=0 THEN item END),max(CASE WHEN side=0 THEN revision END),
 max(CASE WHEN side=1 THEN item END),max(CASE WHEN side=1 THEN revision END) FROM reports GROUP BY k ORDER BY k`)
	if e != nil {
		return e
	}
	defer func() { _ = rs.Close() }()
	for rs.Next() {
		var k string
		var raw [2][]byte
		var rev [2]sql.NullInt64
		if e := rs.Scan(&k, &raw[0], &rev[0], &raw[1], &rev[1]); e != nil {
			return e
		}
		origin := 0
		for i := range raw {
			if rev[i].Valid {
				origin |= 1 << i
			}
		}
		winner := 0
		targetRev := max(rev[0].Int64, rev[1].Int64)
		switch {
		case origin == 2:
			winner = 1
		case origin == 3 && !bytes.Equal(raw[0], raw[1]):
			var r [2]capacityCopyRow
			for i := range r {
				if e = json.Unmarshal(raw[i], &r[i]); e != nil {
					return e
				}
			}
			direction, e := resolveCapacityAncestry(ctx, tx, [2]capacityCutoverStore{a, b}, r)
			if e != nil {
				return e
			}
			winner = direction
			// The target's already-accepted version may arrive late. If copying a
			// different payload into it, the publication ticket must beat that fence.
			if winner == 0 && rev[1].Int64 >= rev[0].Int64 {
				if targetRev == math.MaxInt64 {
					return errors.New("capacity transfer revision exhausted")
				}
				targetRev++
			}
		}
		var r capacityCopyRow
		if e = json.Unmarshal(raw[winner], &r); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO evidence(kind,k,node,hour,origin,payload,revision) VALUES('f',?,?,?,?,?,?)", k, r.Node, r.Clock, origin, raw[winner], targetRev); e != nil {
			return e
		}
	}
	return rs.Err()
}
func resolveCapacityAncestry(ctx context.Context, tx *sql.Tx, st [2]capacityCutoverStore, r [2]capacityCopyRow) (int, error) {
	blocked := fmt.Errorf("conflicting capacity report in hour %d: no proved immutable ancestry; destination unchanged", r[0].Clock)
	algorithm := r[0].Fact.SourceAlgorithm
	if algorithm != r[1].Fact.SourceAlgorithm {
		return 0, blocked
	}
	onlyB, err := newerCapacitySide(ctx, tx, r[0], blocked)
	if err != nil {
		return 0, err
	}
	newer := 0
	if onlyB != 0 {
		newer = 1
	}
	for i := range r {
		when := time.Unix(r[i].Clock, 0).UTC()
		f, e := st[i].ReadCapacityHourInputs(ctx, r[i].Node, when)
		if e != nil {
			return 0, e
		}
		if f != nil && reflect.DeepEqual(r[i].Fact, f) {
			continue
		}
		// Replayed raw rows on a retry may have arrived on the old destination
		// with revision zero but not been published there. Its previous published
		// subset must still reproduce the *entire* older report, including edges.
		if i == newer {
			return 0, blocked
		}
		if algorithm == m.CapacityLegacyCH {
			var ok bool
			f, ok, e = readLegacyCapacity(ctx, st[i], r[i].Node, when, true)
			if e == nil && !ok {
				return 0, blocked
			}
		} else {
			tab := "of_node_capacity_samples"
			if _, ch := st[i].(*clickhouseLogStore); ch {
				tab += chFinal
			}
			confirmed := "(SELECT " + pendingCapacitySignature + " FROM " + tab + " WHERE published_revision>0) AS confirmed_inputs"
			q := strings.ReplaceAll(capacityWindowSQL, "FROM of_node_capacity_samples", "FROM "+confirmed)
			f, e = readCapacityHourInputs(r[i].Node, when, func(args ...any) (capacityWindowRows, error) { return st[i].capacityQuery(ctx, q, args...) })
		}
		if e != nil {
			return 0, e
		}
		if f == nil || !reflect.DeepEqual(r[i].Fact, f) {
			return 0, blocked
		}
	}
	return newer, nil
}

func newerCapacitySide(ctx context.Context, tx *sql.Tx, row capacityCopyRow, blocked error) (int, error) {
	evidenceWindow := "hour<=?"
	switch row.Fact.SourceAlgorithm {
	case m.CapacityAdjacent:
	case m.CapacityLegacyCH:
		// Historical extrema are not a timeline. Only the very same imported
		// immutable baseline (including every field and its pre-counted input
		// markers) permits comparing later extensions within this exact hour.
		var proved int
		e := tx.QueryRowContext(ctx, `SELECT
		 EXISTS(SELECT 1 FROM evidence WHERE node=? AND hour=? AND kind='b' AND origin=3 AND revision=1)
		 AND NOT EXISTS(SELECT 1 FROM evidence WHERE node=? AND hour=? AND kind='s' AND revision=1 AND (origin<>3 OR ack<>3))`,
			row.Node, row.Clock, row.Node, row.Clock).Scan(&proved)
		if e != nil {
			return 0, e
		}
		if proved == 0 {
			return 0, blocked
		}
		evidenceWindow = "hour=? AND revision<>1"
	default:
		return 0, blocked
	}
	// Only source samples from this hour or a predecessor can change this
	// report. A sole extra observation in a later unrelated hour is no proof.
	// Raw replay creates identical pending signatures before Apply: the ACK
	// difference is admissible only together with BOTH independent reductions.
	var onlyA, onlyB, ackA, ackB int
	e := tx.QueryRowContext(ctx, `SELECT coalesce(max(origin=1),0),coalesce(max(origin=2),0),coalesce(max(ack=1),0),coalesce(max(ack=2),0)
 FROM evidence WHERE node=? AND kind='s' AND `+evidenceWindow, row.Node, row.Clock).Scan(&onlyA, &onlyB, &ackA, &ackB)
	if e != nil {
		return 0, e
	}
	switch {
	case onlyA == 1 && onlyB == 0:
	case onlyB == 1 && onlyA == 0:
	case onlyA == 0 && onlyB == 0 && ackA != ackB:
		onlyA, onlyB = ackA, ackB
	default:
		return 0, blocked
	}
	return onlyB, nil
}
