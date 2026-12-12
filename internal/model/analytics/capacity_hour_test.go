// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

import (
	"errors"
	"iter"
	"math"
	"testing"
	"time"
)

func capacityCursor(rows ...NodeMetricSnapshot) iter.Seq2[NodeMetricSnapshot, error] {
	return func(yield func(NodeMetricSnapshot, error) bool) {
		for _, s := range rows {
			if !yield(s, nil) {
				return
			}
		}
	}
}

func TestCapacityResetValidityAndReplay(t *testing.T) {
	h := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
	sample := func(id uint64, at time.Time, counter, total int64) NodeMetricSnapshot {
		return NodeMetricSnapshot{NodeID: "a", ID: id, CapturedAt: at, CPUUsagePercent: 10,
			MemoryUsedBytes: 50, MemoryTotalBytes: total, NetworkRxBytes: counter, NetworkTxBytes: counter,
			DiskReadBytes: counter, DiskWriteBytes: counter}
	}
	a, b, c, d := sample(1, h, 100, 100), sample(2, h, 110, 100), sample(3, h.Add(time.Minute), 5, 0), sample(4, h.Add(2*time.Minute), 25, 0)
	got, err := ReduceCapacityHour("a", h, nil, capacityCursor(a, b, b, c, d))
	if err != nil || got == nil {
		t.Fatalf("fold: %v, %v", got, err)
	}
	if got.NetworkRxBytes != 30 || got.NetworkTxBytes != 30 || got.DiskReadBytes != 30 || got.DiskWriteBytes != 30 ||
		got.MemoryUsageCount != 2 || got.MemoryUsageSum != 100 || got.CPUUsageCount != 4 || got.CPUUsageSum != 40 || got.SourceAlgorithm != CapacityAdjacent {
		t.Fatalf("absolute fact: %+v", got)
	}
	// A late row earlier than an existing first row changes this hour and the
	// first following non-empty bucket when it changes the last counter.
	next := h.Add(5 * time.Hour)
	e := sample(5, next, 40, 100)
	one, err := ReduceCapacityHour("a", next, &d, capacityCursor(e))
	if err != nil || one.NetworkRxBytes != 15 {
		t.Fatalf("cross-hour: %+v, %v", one, err)
	}
	f := sample(6, h.Add(59*time.Minute), 32, 100)
	late, err := ReduceCapacityHour("a", h, nil, capacityCursor(a, b, c, d, f))
	if err != nil || late.NetworkRxBytes != 37 {
		t.Fatalf("late changed bucket: %+v, %v", late, err)
	}
	after, err := ReduceCapacityHour("a", next, &f, capacityCursor(e))
	if err != nil || after.NetworkRxBytes != 8 {
		t.Fatalf("late changed successor: %+v, %v", after, err)
	}
	empty, err := ReduceCapacityHour("a", h.Add(time.Hour), &d, capacityCursor())
	if err != nil || empty != nil {
		t.Fatalf("phantom bucket: %+v, %v", empty, err)
	}
	onlyInvalid, err := ReduceCapacityHour("a", h, nil, capacityCursor(c, d))
	if err != nil || onlyInvalid.MemoryUsageCount != 0 || onlyInvalid.MemoryUsageSum != 0 {
		t.Fatalf("invalid denominator: %+v, %v", onlyInvalid, err)
	}
}

func TestCapacityRejectsPartialOrAmbiguousResults(t *testing.T) {
	h := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
	a := NodeMetricSnapshot{NodeID: "a", ID: 1, CapturedAt: h}
	b := a
	b.ID = 2
	conflict := a
	conflict.DiskReadBytes = 1
	overflow := b
	overflow.DiskReadBytes = math.MaxInt64
	c := b
	c.ID = 3
	d := overflow
	d.ID = 4
	nonfinite := a
	nonfinite.CPUUsagePercent = math.NaN()
	cross := a
	cross.NodeID = "b"
	for name, rows := range map[string][]NodeMetricSnapshot{"same key, different value": {a, conflict}, "wrong cursor": {b, a}, "overflow": {a, overflow, c, d}, "nonfinite": {nonfinite}, "wrong node": {cross}} {
		t.Run(name, func(t *testing.T) {
			f, err := ReduceCapacityHour("a", h, nil, capacityCursor(rows...))
			if f != nil || err == nil {
				t.Fatalf("accepted: %+v %v", f, err)
			}
		})
	}
	readErr := errors.New("synthetic cursor stopped")
	f, err := ReduceCapacityHour("a", h, nil, func(y func(NodeMetricSnapshot, error) bool) {
		if y(a, nil) {
			y(b, readErr)
		}
	})
	if !errors.Is(err, readErr) || f != nil {
		t.Fatalf("partial result: %+v, %v", f, err)
	}
}
