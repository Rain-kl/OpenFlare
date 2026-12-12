// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

var errLegacyCoverage = errors.New("covered capacity observations contradict their immutable legacy baseline; original retained")

// Fold only observations explicitly claimed by the old materialized view.
// Retention can leave a strict subset (even none), never a greater population
// or an observation outside an extremum. The immutable range need not equal
// the reported byte sum: old native SUM(MAX-MIN) was computed per physical part.
type legacyCoverage struct {
	n, valid                 int64
	cpu, mem, absCPU, absMem float64
	lo, hi                   [4]int64
}

func (c *legacyCoverage) add(cpu float64, ram, total int64, counter [4]int64) {
	for i, v := range counter {
		if c.n == 0 || v < c.lo[i] {
			c.lo[i] = v
		}
		if c.n == 0 || v > c.hi[i] {
			c.hi[i] = v
		}
	}
	c.n++
	c.cpu += cpu
	c.absCPU += math.Abs(cpu)
	if total > 0 {
		u := 100 * float64(ram) / float64(total)
		c.valid++
		c.mem += u
		c.absMem += math.Abs(u)
	}
}

// Old native partial sums can be merged in a different order. Only reject a
// closed population's sum outside a conservative two-reduction rounding bound.
func outsideLegacySum(sum, want, abs float64, n int64) bool {
	if !math.IsInf(abs, 0) && float64(n+1)*2.220446049250313e-16 < 0.25 {
		bound := (8*2.220446049250313e-16*float64(n+1))*abs + float64(n+1)*1e-307
		return math.Abs(sum-want) > bound
	}
	return false
}

func (c *legacyCoverage) check(f *m.CapacityHour) error {
	if c.n == 0 {
		return nil
	}
	if f == nil || f.SourceAlgorithm != m.CapacityLegacyCH || c.valid > f.MemoryUsageCount || c.n-c.valid > f.CPUUsageCount-f.MemoryUsageCount ||
		(c.n == f.CPUUsageCount && outsideLegacySum(c.cpu, f.CPUUsageSum, c.absCPU, c.n)) ||
		(c.valid == f.MemoryUsageCount && outsideLegacySum(c.mem, f.MemoryUsageSum, c.absMem, c.valid)) {
		return errLegacyCoverage
	}
	for i, pair := range [4][2]*int64{{f.NetworkRxMin, f.NetworkRxMax}, {f.NetworkTxMin, f.NetworkTxMax}, {f.DiskReadMin, f.DiskReadMax}, {f.DiskWriteMin, f.DiskWriteMax}} {
		if pair[0] == nil || pair[1] == nil || c.lo[i] < *pair[0] || c.hi[i] > *pair[1] {
			return errLegacyCoverage
		}
		var missing int64
		if c.lo[i] > *pair[0] {
			missing++
		}
		if c.hi[i] < *pair[1] {
			missing++
		}
		if missing > f.CPUUsageCount-c.n {
			return errLegacyCoverage
		}
	}
	return nil
}

// Validate every revision-1 claim before choosing an authoritative report,
// including identical reports and hours present on just one side. The union
// must admit the historical aggregate and every claimant must own its basis.
func validateFrozenCoverage(ctx context.Context, tx *sql.Tx) error {
	rows, e := tx.QueryContext(ctx, `SELECT kind,payload,origin,ack,revision FROM evidence WHERE kind='b' OR (kind='s' AND revision=1) ORDER BY node,hour,kind,k`)
	if e != nil {
		return e
	}
	defer func() { _ = rows.Close() }()
	var covered legacyCoverage
	var base *m.CapacityHour
	var origin int
	for rows.Next() {
		var k string
		var b []byte
		var a, ack, rev int
		if e := rows.Scan(&k, &b, &a, &ack, &rev); e != nil {
			return e
		}
		var r capacityCopyRow
		if e := json.Unmarshal(b, &r); e != nil {
			return e
		}
		if k == "b" {
			if e := covered.check(base); e != nil {
				return e
			}
			if r.Fact == nil || r.Fact.SourceAlgorithm != m.CapacityLegacyCH || rev != 1 {
				return errLegacyCoverage
			}
			base, origin, covered = r.Fact, a, legacyCoverage{}
			continue
		}
		if base == nil || base.NodeID != r.Node || base.Hour != r.Clock/3600000*3600 || ack&^origin != 0 || len(r.Values) != 6 {
			return errLegacyCoverage
		}
		v := r.Values
		covered.add(r.CPU, v[0], v[1], [4]int64{v[2], v[3], v[4], v[5]})
	}
	if e = rows.Err(); e != nil {
		return e
	}
	return covered.check(base)
}

// Verify old baselines/covered markers on the destination are still a subset
// of the already validated plan. This runs before pruning or publishing, also
// on retry; ordinary raw replay only creates pending (revision zero) samples.
func (p *FrozenCapacityTransfer) checkBeforeReplayApply(ctx context.Context) error {
	tx, e := p.spool.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	if _, e = tx.ExecContext(ctx, "UPDATE evidence SET seen=0 WHERE seen<>0 AND kind='b'"); e != nil {
		return e
	}
	return walkCapacityCopy(ctx, p.dst, p.floor, true, func(r capacityCopyRow) error {
		k, e := r.key()
		if e != nil {
			return e
		}
		rev := r.Revision
		r.Revision = 0
		buf, e := json.Marshal(r)
		if e != nil {
			return e
		}
		var ok int
		if r.Kind == "b" {
			rs, e := tx.ExecContext(ctx, "UPDATE evidence SET seen=1 WHERE kind='b' AND k=? AND payload=? AND revision=?", k, buf, rev)
			if e != nil {
				return e
			}
			n, e := rs.RowsAffected()
			if e != nil {
				return e
			}
			if n != 1 {
				return errLegacyCoverage
			}
			return nil
		}
		baseKey, e := (capacityCopyRow{Node: r.Node, Clock: r.Clock / 3600000 * 3600}).key()
		if e != nil {
			return e
		}
		e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM evidence WHERE kind='s' AND k=? AND payload=? AND revision=1)
		  AND EXISTS(SELECT 1 FROM evidence WHERE kind='b' AND k=? AND seen=1)`, k, buf, baseKey).Scan(&ok)
		if e != nil {
			return e
		}
		if ok == 0 {
			return errLegacyCoverage
		}
		return nil
	})
}
