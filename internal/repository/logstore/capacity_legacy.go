// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"math"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// A sealed bucket has no recoverable event order. Preserve the original
// reported bytes (which may differ from global max-min across old parts),
// extending them only when a newly observed value lies outside known extrema.
// This never turns a min/max pair into a fictional sequence of counter resets.
func extendLegacyCapacity(ctx context.Context, s capacityCutoverStore, node string, h time.Time) (*m.CapacityHour, bool, error) {
	return readLegacyCapacity(ctx, s, node, h, false)
}

// confirmedOnly is used to prove the pre-replay report on a frozen destination:
// a newly replayed pending sample is observable, but is not an acknowledged
// contribution to the old report. Keep scanning it for identity conflicts.
func readLegacyCapacity(ctx context.Context, s capacityCutoverStore, node string, h time.Time, confirmedOnly bool) (*m.CapacityHour, bool, error) {
	baseRow, ok, e := legacyBaseline(ctx, s, node, h)
	if e != nil || !ok {
		return nil, ok, e
	}
	fact := *baseRow
	table := transferSamples

	if _, ch := s.(*clickhouseLogStore); ch {
		table += chFinal

	}
	// Revision 1 marks existing raw evidence already counted by the immutable
	// historical report; live publication tickets begin at 2. Inspect all
	// versions of the logical source key to detect a conflicting re-delivery.
	q := "SELECT " + pendingCapacitySignature + ",max(published_revision) FROM " + table + " WHERE node_id=? AND sample_ms>=? AND sample_ms<? GROUP BY " + pendingCapacitySignature + " ORDER BY " + pendingCapacityValues
	rs, e := s.capacityQuery(ctx, q, node, h.UnixMilli(), h.Add(time.Hour).UnixMilli())
	if e != nil {
		return nil, true, e
	}
	defer func() { _ = rs.Close() }()
	var covered legacyCoverage
	base := fact
	// The report extends its own extrema in place. Keep the original values for proof.
	for _, bound := range []**int64{&fact.NetworkRxMin, &fact.NetworkRxMax, &fact.NetworkTxMin, &fact.NetworkTxMax, &fact.DiskReadMin, &fact.DiskReadMax, &fact.DiskWriteMin, &fact.DiskWriteMax} {
		value := **bound
		*bound = &value
	}
	var prev *capacitySample
	for rs.Next() {
		var r capacitySample
		var rev int64
		if e := rs.Scan(&r.node, &r.ms, &r.id, &r.cpu, &r.ram, &r.total, &r.rx, &r.tx, &r.read, &r.written, &rev); e != nil {
			return nil, true, e
		}
		if r.id != 0 && prev != nil && prev.ms == r.ms && prev.id == r.id {
			return nil, true, errors.New("conflicting capacity sample in historical hour")
		}
		prev = &r
		if rev == 1 {
			covered.add(r.cpu, r.ram, r.total, [4]int64{r.rx, r.tx, r.read, r.written})
			continue
		}
		if confirmedOnly && rev == 0 {
			continue
		}
		if err := extendHistoricalRange(&fact, r); err != nil {
			return nil, true, err
		}
	}
	if e := rs.Err(); e != nil {
		return nil, true, e
	}
	if e := covered.check(&base); e != nil {
		return nil, true, e
	}
	if e := fact.Validate(); e != nil {
		return nil, true, e
	}
	fact.Revision = 0
	return &fact, true, nil
}

func extendHistoricalRange(fact *m.CapacityHour, r capacitySample) error {
	if fact.CPUUsageCount == math.MaxInt64 {
		return errors.New("historical capacity count overflow")
	}
	fact.CPUUsageCount++
	fact.CPUUsageSum += r.cpu
	if r.total > 0 {
		fact.MemoryUsageCount++
		fact.MemoryUsageSum += 100 * float64(r.ram) / float64(r.total)
	}
	for _, metric := range []struct {
		v           int64
		lo, hi, sum *int64
	}{
		{r.rx, fact.NetworkRxMin, fact.NetworkRxMax, &fact.NetworkRxBytes},
		{r.tx, fact.NetworkTxMin, fact.NetworkTxMax, &fact.NetworkTxBytes},
		{r.read, fact.DiskReadMin, fact.DiskReadMax, &fact.DiskReadBytes},
		{r.written, fact.DiskWriteMin, fact.DiskWriteMax, &fact.DiskWriteBytes},
	} {
		var grow int64
		if metric.v < *metric.lo {
			grow = *metric.lo - metric.v
			*metric.lo = metric.v
		}
		if metric.v > *metric.hi {
			grow = metric.v - *metric.hi
			*metric.hi = metric.v
		}
		if grow < 0 || grow > math.MaxInt64-*metric.sum {
			return errors.New("historical capacity range overflow")
		}
		*metric.sum += grow
	}
	return nil
}

func legacyBaseline(ctx context.Context, s capacityCutoverStore, node string, h time.Time) (*m.CapacityHour, bool, error) {
	key := m.CapacityHourKey{NodeID: node, Hour: h.Unix() - 1}
	rows, e := s.ListLegacyCapacityFacts(ctx, h.Unix(), &key, 1)
	if e != nil {
		return nil, false, e
	}
	if len(rows) == 0 || rows[0].NodeID != node || rows[0].Hour != h.Unix() {
		return nil, false, nil
	}
	fact := rows[0]
	if e := fact.Validate(); e != nil {
		return nil, true, e
	}
	if fact.SourceAlgorithm != m.CapacityLegacyCH {
		return nil, true, errors.New("invalid immutable capacity baseline")
	}
	return &fact, true, nil
}
