// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCapacityFactsRoundTrip(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		store, err := logstore.BuildForMigration(context.Background(), dialect)
		require.NoError(t, err)
		exerciseNaturalCapacityIdentity(t, store.Observability)
		// A raw primary ID replay with different content must not commit any
		// member of the mixed transaction; same-content replays above are accepted.
		bad := m.NodeMetricSnapshot{NodeID: "r2b-wire-identity", ID: 99801, CapturedAt: time.Now().UTC().Truncate(time.Hour).Add(-17 * time.Hour), NetworkRxBytes: 9999}
		fresh := bad
		fresh.ID = 99809
		require.ErrorContains(t, store.Observability.BatchInsertNodeMetricSnapshots(t.Context(), []m.NodeMetricSnapshot{fresh, bad}), "conflicting immutable")
		var n int64
		require.NoError(t, conn.Model(&m.NodeMetricSnapshot{}).Where("id=?", fresh.ID).Count(&n).Error)
		require.Zero(t, n)
		exerciseCapacityFacts(t, store.Observability)
		exerciseActiveCapacity(t, store.Observability, dialect)
		exerciseFrozenMetricWindow(t, store.Observability)
		exerciseCapacityRetention(t, store.Observability)
		exercisePendingCapacity(t, store.Observability, nil)
		exerciseHotCapacityHour(t, store.Observability)
		exerciseHistoricalRawBackfill(t, store.Observability, func() {
			require.NoError(t, conn.Exec("DELETE FROM of_node_capacity_samples WHERE node_id=?", "r2b-upgrade").Error)
		})
	})
}

func exerciseCapacityFacts(t *testing.T, s logstore.ObservabilityStore) {
	t.Helper()
	ctx := context.Background()
	h := time.Now().UTC().Truncate(time.Hour).Unix()
	lo, hi := int64(5), int64(110)
	old := m.CapacityHour{NodeID: "b", Hour: h, SourceAlgorithm: m.CapacityLegacyCH, Revision: 1, CPUUsageSum: 40, CPUUsageCount: 4, MemoryUsageSum: 100, MemoryUsageCount: 2, NetworkRxBytes: 105, NetworkTxBytes: 105, DiskReadBytes: 105, DiskWriteBytes: 105, NetworkRxMin: &lo, NetworkRxMax: &hi, NetworkTxMin: &lo, NetworkTxMax: &hi, DiskReadMin: &lo, DiskReadMax: &hi, DiskWriteMin: &lo, DiskWriteMax: &hi}
	newer := m.CapacityHour{NodeID: "a", Hour: h, SourceAlgorithm: m.CapacityAdjacent, Revision: 2, CPUUsageSum: 20, CPUUsageCount: 2, MemoryUsageSum: 50, MemoryUsageCount: 1, NetworkRxBytes: 30}
	stale := newer
	stale.Revision = 1
	stale.NetworkRxBytes = 25
	for _, rows := range [][]m.CapacityHour{{old, stale}, {newer}, {newer}, {stale}} {
		require.NoError(t, s.PutCapacityFacts(ctx, rows))
	}
	first, err := s.ListCapacityFacts(ctx, h, nil, 1)
	require.NoError(t, err)
	require.Equal(t, []m.CapacityHour{newer}, first)
	report, err := s.ListMetricHourly(ctx, "", time.Unix(h, 0).UTC())
	require.NoError(t, err)
	require.NotEmpty(t, report)
	require.Equal(t, 2, report[0].ReportedNodes)
	require.InDelta(t, 10, report[0].AverageCPUUsagePercent, 1e-8)
	require.InDelta(t, 50, report[0].AverageMemoryUsagePercent, 1e-8)
	require.EqualValues(t, 135, report[0].NetworkRxBytes)
	filtered, err := s.ListMetricHourly(ctx, "a", time.Unix(h, 0).UTC())
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	require.EqualValues(t, 30, filtered[0].NetworkRxBytes)

	key := first[0].Key()
	page2, err := s.ListCapacityFacts(ctx, h, &key, 1)
	require.NoError(t, err)
	require.Equal(t, []m.CapacityHour{old}, page2)
	key = page2[0].Key()
	end, err := s.ListCapacityFacts(ctx, h, &key, 1)
	require.NoError(t, err)
	require.Empty(t, end)
	empty, err := s.ListCapacityFacts(ctx, h+3600, nil, 1)
	require.NoError(t, err)
	require.Empty(t, empty)
}

// 三种后端的真实公开批量写入 → 原始样本冻结窗口 → 有版本事实存取。
// 回填不会仅凭一个存在的小时推断旧来源覆盖完整，切换仍由上层把关。
func exerciseFrozenMetricWindow(t *testing.T, s logstore.ObservabilityStore) {
	t.Helper()
	ctx := context.Background()
	h := time.Now().UTC().Truncate(time.Hour).Add(-24 * time.Hour)
	const node = "r2b-raw"
	sample := func(i int, at time.Time, rx, mem int64) m.NodeMetricSnapshot {
		return m.NodeMetricSnapshot{ID: uint64(75000 + i), NodeID: node, CapturedAt: at, NetworkRxBytes: rx, MemoryTotalBytes: mem, MemoryUsedBytes: 50, CPUUsagePercent: 0}
	}
	a, b, c, d := sample(1, h, 100, 100), sample(2, h, 110, 100), sample(3, h.Add(time.Minute), 5, 0), sample(4, h.Add(2*time.Minute), 25, 0)
	e := sample(5, h.Add(5*time.Hour), 40, 100)
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{d, b, e}))
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{c, a}))
	read := func(at time.Time, want int64, count int64) *m.CapacityHour {
		t.Helper()
		f, err := s.ReadCapacityHourInputs(ctx, node, at)
		require.NoError(t, err)
		require.NotNil(t, f)
		require.Equal(t, want, f.NetworkRxBytes)
		require.Equal(t, count, f.CPUUsageCount)
		return f
	}
	f := read(h, 30, 4)
	require.Equal(t, int64(2), f.MemoryUsageCount)
	require.Equal(t, 50., f.MemoryUsageSum/float64(f.MemoryUsageCount))
	read(h.Add(5*time.Hour), 15, 1)
	touched := []m.CapacityHourKey{{NodeID: node, Hour: h.Unix()}, {NodeID: node, Hour: h.Unix()}}
	require.NoError(t, s.PublishFrozenCapacityHours(ctx, touched, 1))
	require.NoError(t, s.PublishFrozenCapacityHours(ctx, touched, 1))
	empty, err := s.ReadCapacityHourInputs(ctx, node, h.Add(2*time.Hour))
	require.NoError(t, err)
	require.Nil(t, empty)
	// Physical raw expiry must not remove the ordered capacity evidence.
	_, err = s.DeleteMetricSnapshotsBefore(ctx, h.Add(6*time.Hour))
	require.NoError(t, err)
	require.Eventually(t, func() bool { raw, e := s.ListMetricSnapshots(ctx, node, h, 20); return e == nil && len(raw) == 0 }, 8*time.Second, 25*time.Millisecond)
	read(h, 30, 4)
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{sample(6, h.Add(59*time.Minute), 32, 100)}))
	read(h, 37, 5)
	read(h.Add(5*time.Hour), 8, 1)
	// One touch must discover and republish the true successor five hours away.
	// Reusing an old revision with different totals must fail before either write.
	require.ErrorContains(t, s.PublishFrozenCapacityHours(ctx, touched, 1), "conflicting")
	require.NoError(t, s.PublishFrozenCapacityHours(ctx, touched, 2))
	require.NoError(t, s.PublishFrozenCapacityHours(ctx, touched, 2))
	rows, err := s.ListCapacityFacts(ctx, h.Unix(), nil, 32)
	require.NoError(t, err)
	var found []int64
	for _, r := range rows {
		if r.NodeID == node {
			found = append(found, r.NetworkRxBytes)
			require.Equal(t, int64(2), r.Revision)
		}
	}
	require.Equal(t, []int64{37, 8}, found)
	// Same endpoint, extrema, count and sum before expiry; the single late
	// interior point has different answers depending on its two true neighbors.
	const lateMS = 100 * time.Millisecond
	day := h.Add(-10 * 24 * time.Hour)
	for i, vals := range [][]int64{{0, 0, 10}, {0, 10, 10}} {
		branch := fmt.Sprintf("r2b-interior-%d", i)
		var originals []m.NodeMetricSnapshot
		for j, v := range vals {
			r := sample(100+10*i+j, day.Add(time.Duration(j)*time.Second), v, 100)
			r.NodeID = branch
			originals = append(originals, r)
		}
		require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, originals))
		before, e := s.ReadCapacityHourInputs(ctx, branch, day)
		require.NoError(t, e)
		require.Equal(t, int64(10), before.NetworkRxBytes)
		_, e = s.DeleteMetricSnapshotsBefore(ctx, day.Add(time.Hour))
		require.NoError(t, e)
		require.Eventually(t, func() bool { raw, e := s.ListMetricSnapshots(ctx, branch, day, 20); return e == nil && len(raw) == 0 }, 8*time.Second, 25*time.Millisecond)
		point := sample(108+10*i, day.Add(time.Second+lateMS), 5, 100)
		point.NodeID = branch
		require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{point}))
		got, e := s.ReadCapacityHourInputs(ctx, branch, day)
		require.NoError(t, e)
		require.Equal(t, []int64{10, 15}[i], got.NetworkRxBytes)
	}

}

func exerciseHistoricalRawBackfill(t *testing.T, s logstore.ObservabilityStore, removeSyntheticProjection func()) {
	t.Helper()
	ctx := context.Background()
	const node = "r2b-upgrade"
	// The edge protocol normally timestamps in whole seconds. Test subsecond DB
	// stored data too, with millisecond plus submillisecond digits.
	hour := time.Now().UTC().Truncate(time.Hour).Add(-50 * time.Hour)
	vals := []int64{2, 8, 1, 4}
	rows := make([]m.NodeMetricSnapshot, len(vals))
	for i, val := range vals {
		ts := hour.Add(time.Duration(i)*time.Millisecond + time.Duration(999100)*time.Nanosecond)
		rows[i] = m.NodeMetricSnapshot{ID: uint64(90000 + i), NodeID: node, CapturedAt: ts, CPUUsagePercent: float64(i), MemoryUsedBytes: val, MemoryTotalBytes: 10, NetworkRxBytes: val}
	}
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, rows))
	expected, e := s.ReadCapacityHourInputs(ctx, node, hour)
	require.NoError(t, e)
	require.NotNil(t, expected)
	require.Equal(t, int64(9), expected.NetworkRxBytes)
	removeSyntheticProjection()
	empty, e := s.ReadCapacityHourInputs(ctx, node, hour)
	require.NoError(t, e)
	require.Nil(t, empty)
	for i := 0; i < 2; i++ {
		require.NoError(t, s.BackfillCapacityHourInputs(ctx, node, hour))
		again, e := s.ReadCapacityHourInputs(ctx, node, hour)
		require.NoError(t, e)
		require.Equal(t, expected, again)
	}
	raw, e := s.ListMetricSnapshots(ctx, node, hour, len(rows)+1)
	require.NoError(t, e)
	require.Len(t, raw, len(rows))
	require.Error(t, s.BackfillCapacityHourInputs(ctx, node, hour.Add(time.Second)))
}

func exerciseCapacityRetention(t *testing.T, s logstore.ObservabilityStore) {
	t.Helper()
	ctx := context.Background()
	d := 30 * 24 * time.Hour
	cut := time.Now().UTC().Add(-d).Truncate(time.Hour).Add(time.Hour)
	clock := cut.Add(d).Add(-time.Nanosecond)
	add := func(node string, id uint64, at time.Time, rx int64) {
		require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{{ID: id, NodeID: node, CapturedAt: at, NetworkRxBytes: rx, DiskReadBytes: rx, MemoryUsedBytes: 1, MemoryTotalBytes: 2, CPUUsagePercent: 42}}))
	}
	names := []string{"boundary-a", "boundary-b"}
	for i, n := range names {
		id := uint64(120000 + i*20)
		add(n, 0, cut.Add(-time.Second), []int64{8, 50}[i])
		add(n, 0, cut.Add(-time.Second), 3)
		add(n, id+2, cut.Add(time.Minute), 5)
		add(n, id+3, cut.Add(2*time.Minute), 10)
		require.NoError(t, s.PublishFrozenCapacityHours(ctx, []m.CapacityHourKey{{NodeID: n, Hour: cut.Add(-time.Hour).Unix()}}, 1))
	}
	for i := 0; i < 2; i++ {
		require.NoError(t, s.PruneFrozenCapacityAt(ctx, clock))
	}
	for i, n := range names {
		expired, e := s.ReadCapacityHourInputs(ctx, n, cut.Add(-time.Hour))
		require.NoError(t, e)
		require.Nil(t, expired)
		pre, e := s.ReadCapacityHourInputs(ctx, n, cut)
		require.NoError(t, e)
		require.NotNil(t, pre)
		require.Equal(t, int64(5), pre.NetworkRxBytes)
		// Identical old visible deltas now split: 8→20→5→10 = 17 vs 50→20→5→10 = 5.
		add(n, uint64(120004+i*20), cut.Add(30*time.Second), 20)
		post, e := s.ReadCapacityHourInputs(ctx, n, cut)
		require.NoError(t, e)
		require.NotNil(t, post)
		require.Equal(t, []int64{17, 5}[i], post.NetworkRxBytes)
		require.Equal(t, int64(3), post.CPUUsageCount)
		require.Equal(t, int64(3), post.MemoryUsageCount)
		// The actual last pre-cut observation has gone. A much older, newly-arrived
		// sample cannot substitute for it, even after a second backfill/cleanup.
		add(n, uint64(120005+i*20), cut.Add(-25*time.Hour), 1)
		require.NoError(t, s.BackfillCapacityHourInputs(ctx, n, cut.Add(-25*time.Hour)))
		post, e = s.ReadCapacityHourInputs(ctx, n, cut)
		require.NoError(t, e)
		require.NotNil(t, post)
		require.Equal(t, []int64{17, 5}[i], post.NetworkRxBytes)
		old, e := s.ReadCapacityHourInputs(ctx, n, cut.Add(-25*time.Hour))
		require.NoError(t, e)
		require.Nil(t, old)
	}
	// A remote facts INSERT can complete after the cutoff commits. Retired hours
	// must be invisible before the next physical sweep, not only after deletion.
	retired := m.CapacityHour{NodeID: "gone-before-floor", Hour: cut.Add(-time.Hour).Unix(), CPUUsageCount: 1, SourceAlgorithm: m.CapacityAdjacent, Revision: 8}
	require.NoError(t, s.PutCapacityFacts(ctx, []m.CapacityHour{retired}))
	look := retired.Key()
	look.Hour--
	visible, e := s.ListCapacityFacts(ctx, retired.Hour, &look, 1)
	require.NoError(t, e)
	if len(visible) > 0 {
		require.NotEqual(t, retired.Key(), visible[0].Key())
	}
	require.ErrorContains(t, s.PruneFrozenCapacityAt(ctx, clock.Add(-time.Hour)), "backwards")
	// Both nodes now have no retained samples. The next physical sweep forgets
	// their four endpoint counters as well. A later reappearance starts afresh.
	require.NoError(t, s.PruneFrozenCapacityAt(ctx, clock.Add(time.Hour)))
	add(names[0], 120098, cut.Add(-25*time.Hour), 1)
	add(names[0], 120099, cut.Add(4*time.Hour), 100)
	fresh, e := s.ReadCapacityHourInputs(ctx, names[0], cut.Add(4*time.Hour))
	require.NoError(t, e)
	require.NotNil(t, fresh)
	require.Zero(t, fresh.NetworkRxBytes)
}

// 原始写、事实发布与消费确认间的任一进程重启，必须能在原桶中继续，不重复累加。
func exercisePendingCapacity(t *testing.T, s logstore.ObservabilityStore, compact func()) {
	t.Helper()
	ctx := context.Background()
	h := time.Now().UTC().Truncate(time.Hour).Add(-7 * time.Hour)
	const node = "r2b-durable-pending"
	key := m.CapacityHourKey{NodeID: node, Hour: h.Unix()}
	const initial = 55
	samples := make([]m.NodeMetricSnapshot, 0, initial)
	for i := 0; i < initial; i++ {
		samples = append(samples, m.NodeMetricSnapshot{NodeID: node, ID: uint64(96000 + i), CapturedAt: h.Add(time.Duration(i) * time.Second), NetworkRxBytes: int64(i)})
	}
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, samples))
	// Recovery can seek past a busy hour without scanning every sample into the caller.
	next := m.CapacityHourKey{NodeID: node + "-z", Hour: h.Add(2 * time.Hour).Unix()}
	other := samples[0]
	other.ID = 98000
	other.NodeID = next.NodeID
	other.CapturedAt = time.Unix(next.Hour, 0).UTC()
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{other}))
	before := m.CapacityHourKey{NodeID: "r2b-durable-pendinf", Hour: h.Unix()}
	seek := func(after m.CapacityHourKey, expect m.CapacityHourKey) {
		t.Helper()
		list, e := s.ListPendingCapacityHours(ctx, h.Unix(), &after, 1)
		require.NoError(t, e)
		require.Equal(t, []m.CapacityHourKey{expect}, list)
	}
	seek(before, key)
	seek(key, next)
	// 复现写完事实但还没有确认输入的断点；用另一次调用继续同一持久样本集。
	require.NoError(t, s.PublishFrozenCapacityHours(ctx, []m.CapacityHourKey{key}, 21))
	drain := func(rev int64) int {
		t.Helper()
		n, e := s.DrainFrozenCapacityPage(ctx, key, rev)
		require.NoError(t, e)
		return n
	}
	first := drain(22)
	require.Greater(t, first, 0)
	require.Equal(t, initial, first)
	check := func(n, rx int64) {
		t.Helper()
		prior := key
		prior.Hour--
		facts, e := s.ListCapacityFacts(ctx, h.Unix(), &prior, 1)
		require.NoError(t, e)
		require.Len(t, facts, 1)
		require.Equal(t, key, facts[0].Key())
		require.EqualValues(t, n, facts[0].CPUUsageCount)
		require.EqualValues(t, rx, facts[0].NetworkRxBytes)
	}
	check(initial, initial-1)
	// 真正迟到的行位于已确认的毫秒前；禁止用“已看到最大的时间/ID”代替逐签名确认。
	late := samples[0]
	late.ID = 97000
	late.CapturedAt = h.Add(time.Millisecond)
	late.NetworkRxBytes = 100
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{late}))
	require.Equal(t, initial-first+1, drain(23))
	check(initial+1, initial-2+100)
	// 回填和延迟重放可能产生低版本原始行，已确认签名不能因此重新投递。
	require.NoError(t, s.BackfillCapacityHourInputs(ctx, node, h))
	require.Zero(t, drain(24))
	if compact != nil {
		compact()
		require.Zero(t, drain(25))
	}
	seek(before, next)
	check(initial+1, initial-2+100)
}

// 验证无 ID 的旧协议重复上报（独立原始行）与同刻两个明确来源身份不是同一种事。
// 迁移/回填必须保留这个区别；同刻不同观测没有先后顺序，计数器分别取最大值。
func exerciseNaturalCapacityIdentity(t *testing.T, s logstore.ObservabilityStore) {
	t.Helper()
	ctx := context.Background()
	h := time.Now().UTC().Truncate(time.Hour).Add(-17 * time.Hour)
	const node = "r2b-wire-identity"
	natural := m.NodeMetricSnapshot{NodeID: node, CapturedAt: h, NetworkRxBytes: 20}
	for range 2 {
		require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{natural}))
	}
	a := natural
	a.ID = 99801
	a.NetworkRxBytes = 25
	b := a
	b.ID = 99802
	b.NetworkRxBytes = 30
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{b, a}))
	check := func() {
		t.Helper()
		fact, e := s.ReadCapacityHourInputs(ctx, node, h)
		require.NoError(t, e)
		require.NotNil(t, fact)
		require.EqualValues(t, 3, fact.CPUUsageCount)
		require.EqualValues(t, 10, fact.NetworkRxBytes)
	}
	check()
	raw, e := s.ListMetricSnapshotsForMigration(ctx, 0, 128)
	require.NoError(t, e)
	rows := make([]m.NodeMetricSnapshot, 0)
	ids := map[uint64]bool{}
	naturals := 0
	for _, v := range raw {
		if v.NodeID == node {
			rows = append(rows, v)
			ids[v.ID] = true
			if v.CapacityNaturalIdentity {
				naturals++
			}
		}
	}
	require.Len(t, ids, 4)
	require.Equal(t, 2, naturals)
	require.NoError(t, s.BackfillCapacityHourInputs(ctx, node, h))
	check()
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, rows))
	check()
	// 同秒不同观测和重投混合。两个计数器的最大值来自不同的观测。
	x := natural
	x.CapturedAt = h.Add(time.Minute)
	x.NetworkRxBytes, x.DiskReadBytes, x.CPUUsagePercent = 50, 80, 10
	y := x
	y.NetworkRxBytes, y.DiskReadBytes, y.CPUUsagePercent = 40, 90, 20
	next := x
	next.CapturedAt = h.Add(2 * time.Hour)
	next.NetworkRxBytes, next.DiskReadBytes = 60, 100
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{y, next, x, y}))
	key := m.CapacityHourKey{NodeID: node, Hour: h.Unix()}
	n, err := s.DrainFrozenCapacityPage(ctx, key, 20)
	require.NoError(t, err)
	require.Equal(t, 5, n)
	n, err = s.DrainFrozenCapacityPage(ctx, key, 21)
	require.NoError(t, err)
	require.Zero(t, n)
	prior := key
	prior.Hour--
	facts, err := s.ListCapacityFacts(ctx, h.Unix(), &prior, 2)
	require.NoError(t, err)
	require.Len(t, facts, 2)
	require.EqualValues(t, 5, facts[0].CPUUsageCount)
	require.EqualValues(t, 30, facts[0].CPUUsageSum)
	require.EqualValues(t, 30, facts[0].NetworkRxBytes)
	require.EqualValues(t, 90, facts[0].DiskReadBytes)
	require.EqualValues(t, 10, facts[1].NetworkRxBytes)
	require.EqualValues(t, 10, facts[1].DiskReadBytes)
}

// Normal publication must honor the real log database freeze, including when
// the analytics backend is remote. A restored fact clock may be far ahead of
// a freshly restored control database: jump over it instead of starving a node.
func exerciseActiveCapacity(t *testing.T, s logstore.ObservabilityStore, dialect string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
	h := time.Now().UTC().Truncate(time.Hour).Add(-20 * time.Hour)
	key := m.CapacityHourKey{NodeID: "r2b-active", Hour: h.Unix()}
	fixture := m.CapacityHour{NodeID: key.NodeID, Hour: key.Hour, SourceAlgorithm: m.CapacityAdjacent, Revision: 60000, CPUUsageCount: 1, NetworkRxBytes: 2}
	require.NoError(t, s.PutCapacityFacts(ctx, []m.CapacityHour{fixture}))
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{{NodeID: key.NodeID, ID: 99831, CapturedAt: h, NetworkRxBytes: 10}, {NodeID: key.NodeID, ID: 99832, CapturedAt: h.Add(time.Second), NetworkRxBytes: 55}}))
	require.NoError(t, logstore.BeginMigration(ctx))
	_, e := logstore.PublishPendingCapacityHour(ctx, key)
	require.ErrorIs(t, e, logstore.ErrMigrating)
	require.NoError(t, logstore.FinishMigration(ctx, ""))
	n, e := logstore.PublishPendingCapacityHour(ctx, key)
	require.NoError(t, e)
	require.Equal(t, 2, n)
	n, e = logstore.PublishPendingCapacityHour(ctx, key)
	require.NoError(t, e)
	require.Zero(t, n)
	prior := key
	prior.Hour--
	facts, e := s.ListCapacityFacts(ctx, key.Hour, &prior, 1)
	require.NoError(t, e)
	require.Len(t, facts, 1)
	require.Equal(t, key, facts[0].Key())
	require.EqualValues(t, 45, facts[0].NetworkRxBytes)
	require.Greater(t, facts[0].Revision, fixture.Revision)
}

// Exercise the real signature ACK and hour fold using a busy node and a cold neighbour.
// Report actual store work time, not simulated worker polling delays.
func exerciseHotCapacityHour(t *testing.T, s logstore.ObservabilityStore) {
	t.Helper()
	h := time.Now().UTC().Truncate(time.Hour).Add(-9 * time.Hour)
	hot := m.CapacityHourKey{NodeID: "q-load-hot", Hour: h.Unix()}
	cold := m.CapacityHourKey{NodeID: "q-load-other", Hour: h.Unix()}
	const size = 3600
	ctx := t.Context()
	for i := 0; i < size; i += 100 {
		rows := make([]m.NodeMetricSnapshot, 100)
		for j := range rows {
			k := i + j
			rows[j] = m.NodeMetricSnapshot{NodeID: hot.NodeID, ID: uint64(1100000 + k), CapturedAt: h.Add(time.Second * time.Duration(k)), NetworkRxBytes: int64(k)}
		}
		require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, rows))
	}
	require.NoError(t, s.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{{NodeID: cold.NodeID, ID: 1150000, CapturedAt: h}}))
	start := time.Now()
	rev := int64(180010)
	rounds, sum := 0, 0
	for sum < size {
		n, e := s.DrainFrozenCapacityPage(ctx, hot, rev)
		require.NoError(t, e)
		require.Positive(t, n)
		sum += n
		rounds++
		rev++
		if rounds == 1 {
			p, e := s.ListPendingCapacityHours(ctx, hot.Hour, &hot, 1)
			require.NoError(t, e)
			require.Equal(t, []m.CapacityHourKey{cold}, p)
			n, e = s.DrainFrozenCapacityPage(ctx, cold, rev)
			require.NoError(t, e)
			require.Equal(t, 1, n)
			rev++
		}
	}
	require.Equal(t, 1, rounds, "a 1 Hz node must not refold its entire hour for every SQL ACK chunk")
	require.Equal(t, size, sum)
	n, e := s.DrainFrozenCapacityPage(ctx, hot, rev)
	require.NoError(t, e)
	require.Zero(t, n)
	key := hot
	key.Hour--
	facts, e := s.ListCapacityFacts(ctx, hot.Hour, &key, 1)
	require.NoError(t, e)
	require.Len(t, facts, 1)
	require.Equal(t, hot, facts[0].Key())
	require.EqualValues(t, size, facts[0].CPUUsageCount)
	require.EqualValues(t, size-1, facts[0].NetworkRxBytes)
	t.Logf("hot-key drain: samples=%d nonempty folds=%d elapsed=%s; cold node visited after the first hot fold", sum, rounds, time.Since(start))
}

// A failed second SQL ACK must leave its evidence pending even when this
// low-level maintenance method is used outside a wrapping active transaction.
func TestCapacityResumePartialSignatureAck(t *testing.T) {
	conn := testdb.OpenMigratedSQLite(t)
	ctx := t.Context()
	st, e := logstore.BuildForMigration(ctx, "sqlite")
	require.NoError(t, e)
	h := time.Now().UTC().Truncate(time.Hour).Add(-4 * time.Hour)
	key := m.CapacityHourKey{NodeID: "partial-signature-ack", Hour: h.Unix()}
	rows := make([]m.NodeMetricSnapshot, 200)
	for i := range rows {
		rows[i] = m.NodeMetricSnapshot{ID: uint64(i + 1), NodeID: key.NodeID, CapturedAt: h.Add(time.Duration(i+1) * time.Millisecond), NetworkRxBytes: int64(i + 1)}
	}
	require.NoError(t, st.Observability.BatchInsertNodeMetricSnapshots(ctx, rows))
	require.NoError(t, conn.Exec("CREATE TEMP TRIGGER stop_ack BEFORE UPDATE OF published_revision ON of_node_capacity_samples WHEN NEW.sample_id=100 BEGIN SELECT RAISE(ABORT,'injected ACK stop'); END").Error)
	_, e = st.Observability.DrainFrozenCapacityPage(ctx, key, 20)
	require.ErrorContains(t, e, "injected ACK stop")
	var acknowledged int
	require.NoError(t, conn.Raw("SELECT count(*) FROM of_node_capacity_samples WHERE published_revision=20 AND node_id=?", key.NodeID).Scan(&acknowledged).Error)
	require.Positive(t, acknowledged)
	require.Less(t, acknowledged, len(rows))
	require.NoError(t, conn.Exec("DROP TRIGGER stop_ack").Error)
	// Insert an older observation only after the first fold and partial ACK.
	require.NoError(t, st.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{{ID: 1001, NodeID: key.NodeID, CapturedAt: h}}))
	n, e := st.Observability.DrainFrozenCapacityPage(ctx, key, 21)
	require.NoError(t, e)
	require.Equal(t, len(rows)+1-acknowledged, n)
	prior := key
	prior.Hour--
	facts, e := st.Observability.ListCapacityFacts(ctx, key.Hour, &prior, 1)
	require.NoError(t, e)
	require.Len(t, facts, 1)
	require.EqualValues(t, len(rows)+1, facts[0].CPUUsageCount)
	require.EqualValues(t, len(rows), facts[0].NetworkRxBytes)
	n, e = st.Observability.DrainFrozenCapacityPage(ctx, key, 22)
	require.NoError(t, e)
	require.Zero(t, n)
}
