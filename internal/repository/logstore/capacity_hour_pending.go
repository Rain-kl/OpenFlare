// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// 单次回放只查看指定节点的一个小时；两端采用同一签名构成样本身份。容量聚合和下一
// 个小时都成功发布后，才确认本次实际读到的签名。稍后到达的不同输入不会被旧批次确认。
// Capture a bounded set of immutable signatures before folding, large enough for
// a full hour at one sample/second. The much smaller SQL bind limit must not
// force another scan and publication of the same hour for every UPDATE.
const capacityPendingPageSize = 4096
const pendingCapacitySignature = "node_id, " + pendingCapacityValues
const pendingCapacityValues = "sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes"

type capacitySample struct {
	node                              string
	ms, id                            int64
	cpu                               float64
	ram, total, rx, tx, read, written int64
}

func (r *capacitySample) args() []any {
	return []any{r.node, r.ms, r.id, r.cpu, r.ram, r.total, r.rx, r.tx, r.read, r.written}
}

type capacityPendingStore interface {
	pendingCapacitySamples(context.Context, m.CapacityHourKey) ([]capacitySample, error)
	acknowledgeCapacitySamples(context.Context, []capacitySample, int64) error
	PublishFrozenCapacityHours(context.Context, []m.CapacityHourKey, int64) error
}

func drainFrozenCapacityPage(ctx context.Context, s capacityPendingStore, key m.CapacityHourKey, rev int64) (int, error) {
	if key.NodeID == "" || key.Hour < 0 || key.Hour > 253402297200 || key.Hour%3600 != 0 || rev <= 1 {
		return 0, errors.New("invalid pending capacity hour or revision")
	}
	page, err := s.pendingCapacitySamples(ctx, key)
	if err != nil || len(page) == 0 {
		return 0, err
	}
	if err = s.PublishFrozenCapacityHours(ctx, []m.CapacityHourKey{key}, rev); err != nil {
		return 0, err
	}
	if err = s.acknowledgeCapacitySamples(ctx, page, rev); err != nil {
		return 0, err
	}
	return len(page), nil
}

func (s *gormLogStore) DrainFrozenCapacityPage(ctx context.Context, key m.CapacityHourKey, rev int64) (int, error) {
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	return drainFrozenCapacityPage(ctx, s, key, rev)
}
func (s *clickhouseLogStore) DrainFrozenCapacityPage(ctx context.Context, key m.CapacityHourKey, rev int64) (int, error) {
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	return drainFrozenCapacityPage(ctx, s, key, rev)
}
func readPendingCapacity(key m.CapacityHourKey, table, suffix string, open func(string, ...any) (capacityWindowRows, error)) ([]capacitySample, error) {
	q := "SELECT " + pendingCapacityValues + " FROM " + table + " WHERE node_id=? AND sample_ms>=? AND sample_ms<? AND published_revision=0 AND sample_ms>=1000*" + capacityFloorSQL + " ORDER BY " + pendingCapacitySignature + " LIMIT ?" + suffix
	rows, err := open(q, key.NodeID, key.Hour*1000, (key.Hour+3600)*1000, capacityPendingPageSize)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var results []capacitySample
	for rows.Next() {
		r := capacitySample{node: key.NodeID}
		if err = rows.Scan(&r.ms, &r.id, &r.cpu, &r.ram, &r.total, &r.rx, &r.tx, &r.read, &r.written); err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	return results, rows.Err()
}
func (s *gormLogStore) pendingCapacitySamples(ctx context.Context, key m.CapacityHourKey) ([]capacitySample, error) {
	return readPendingCapacity(key, "of_node_capacity_samples", "", func(q string, args ...any) (capacityWindowRows, error) {
		return s.db.WithContext(ctx).Raw(q, args...).Rows()
	})
}
func (s *clickhouseLogStore) pendingCapacitySamples(ctx context.Context, key m.CapacityHourKey) ([]capacitySample, error) {
	c, err := chConn()
	if err != nil {
		return nil, err
	}
	// 使用 FINAL 后才判断确认状态；旧写回迟到以及后台尚未合并时取值仍一致。
	return readPendingCapacity(key, "of_node_capacity_samples FINAL", capacityExactReadSettings, func(q string, args ...any) (capacityWindowRows, error) { return c.Query(ctx, q, args...) })
}
func (s *gormLogStore) acknowledgeCapacitySamples(ctx context.Context, rows []capacitySample, rev int64) error {
	// 96 ten-column signatures plus revision fit even SQLite's 999-bind limit.
	// Only signatures captured before the fold can be acknowledged. If direct
	// frozen maintenance stops between chunks, the remaining inputs stay dirty.
	for chunk := range slices.Chunk(rows, 96) {
		args := make([]any, 1, 1+10*len(chunk))
		args[0] = rev
		for _, r := range chunk {
			args = append(args, r.args()...)
		}
		binds := strings.TrimSuffix(strings.Repeat("(?,?,?,?,?,?,?,?,?,?),", len(chunk)), ",")
		if err := s.db.WithContext(ctx).Exec("UPDATE of_node_capacity_samples SET published_revision=? WHERE published_revision=0 AND ("+pendingCapacitySignature+") IN ("+binds+")", args...).Error; err != nil {
			return err
		}
	}
	return nil
}
func (s *clickhouseLogStore) acknowledgeCapacitySamples(ctx context.Context, rows []capacitySample, rev int64) error {
	return chBatchInsert(ctx, s, "INSERT INTO of_node_capacity_samples ("+pendingCapacitySignature+", published_revision)", len(rows), func(batch driver.Batch, _ time.Time) error {
		for _, r := range rows {
			if err := batch.Append(append(r.args(), rev)...); err != nil {
				return err
			}
		}
		return nil
	})
}

// Bind exactness on each SELECT that contributes to publication, not on a
// probe of a different pooled session. SQL settings leave admin limits intact:
// a limit breach (or a profile that cannot run these modes) fails before ACK.
// Do not push the pending predicate ahead of FINAL or cache an old revision.
const capacityExactReadSettings = " SETTINGS read_overflow_mode='throw',read_overflow_mode_leaf='throw'," +
	"timeout_overflow_mode='throw',timeout_overflow_mode_leaf='throw',group_by_overflow_mode='throw'," +
	"result_overflow_mode='throw',distinct_overflow_mode='throw',sort_overflow_mode='throw'," +
	"join_overflow_mode='throw',set_overflow_mode='throw',transfer_overflow_mode='throw'," +
	"optimize_move_to_prewhere_if_final=0,use_query_cache=0,final=0"

// The queue persists in the evidence itself. Seek by physical key, without
// grouping/sorting every dirty sample merely to find the next few hours. A
// short result may contain one busy hour: only the empty page ends a sweep.
// An insertion behind this sweep's cursor is picked up by the next sweep.
func listPendingCapacityHours(since int64, after *m.CapacityHourKey, limit int, table, suffix string, open func(string, ...any) (capacityWindowRows, error)) ([]m.CapacityHourKey, error) {
	if since < 0 || since > 253402297200 || since%3600 != 0 || limit < 1 || limit > migrationPageSize {
		return nil, errors.New("invalid pending capacity sweep")
	}
	q := "SELECT node_id,sample_ms FROM " + table + " WHERE published_revision=0 AND sample_ms>=? AND sample_ms>=1000*" + capacityFloorSQL
	args := []any{since * 1000}
	if after != nil {
		if after.NodeID == "" || after.Hour < since || after.Hour > 253402297200 || after.Hour%3600 != 0 {
			return nil, errors.New("invalid pending capacity cursor")
		}
		q += " AND (node_id,sample_ms) > (?,?)"
		args = append(args, after.NodeID, (after.Hour+3600)*1000-1)
	}
	args = append(args, limit)
	rows, e := open(q+" ORDER BY node_id,sample_ms,sample_id LIMIT ?"+suffix, args...)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	var out []m.CapacityHourKey
	for rows.Next() {
		var node string
		var ms int64
		if e := rows.Scan(&node, &ms); e != nil {
			return nil, e
		}
		key := m.CapacityHourKey{NodeID: node, Hour: ms / 3600000 * 3600}
		if len(out) == 0 || out[len(out)-1] != key {
			out = append(out, key)
		}
	}
	return out, rows.Err()
}
func (s *gormLogStore) ListPendingCapacityHours(ctx context.Context, since int64, after *m.CapacityHourKey, limit int) ([]m.CapacityHourKey, error) {
	return listPendingCapacityHours(since, after, limit, "of_node_capacity_samples", "", func(q string, args ...any) (capacityWindowRows, error) {
		return s.db.WithContext(ctx).Raw(q, args...).Rows()
	})
}
func (s *clickhouseLogStore) ListPendingCapacityHours(ctx context.Context, since int64, after *m.CapacityHourKey, limit int) ([]m.CapacityHourKey, error) {
	c, e := chConn()
	if e != nil {
		return nil, e
	}
	return listPendingCapacityHours(since, after, limit, "of_node_capacity_samples FINAL", capacityExactReadSettings, func(q string, args ...any) (capacityWindowRows, error) { return c.Query(ctx, q, args...) })
}
