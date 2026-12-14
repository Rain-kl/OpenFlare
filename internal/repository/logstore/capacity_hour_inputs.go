// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// 从三库相同的窄样本表读取单个小时。调用方负责写入栅栏与历史覆盖验证。
// 上一条仅取键，再读取该键所有不同内容，避免 ClickHouse 尚未合并的冲突被 LIMIT 1 遮盖。
// 两个范围都按 (node_id,sample_ms,sample_id) 索引，只流式返回实际存在的样本。
const capacityInputColumns = "sample_id, node_id, sample_ms, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes"
const capacityWindowSQL = `WITH previous_input AS (
 SELECT sample_ms,sample_id FROM of_node_capacity_samples
 WHERE node_id = ? AND sample_ms < ? AND sample_ms >= 1000*` + capacityFloorSQL + ` ORDER BY sample_ms DESC,sample_id DESC LIMIT 1
), predecessor AS (
 SELECT sample_ms,sample_id FROM previous_input WHERE NOT EXISTS (
  SELECT 1 FROM of_node_capacity_hours WHERE node_id=? AND baseline AND hour*1000<?
  AND (hour+3600)*1000>(SELECT min(sample_ms) FROM previous_input)
 )
) SELECT ` + capacityInputColumns + ` FROM (
 SELECT DISTINCT ` + capacityInputColumns + ` FROM of_node_capacity_samples
 WHERE node_id = ? AND (sample_ms,sample_id) IN (SELECT sample_ms,sample_id FROM predecessor)
 UNION ALL
 SELECT ` + capacityInputColumns + ` FROM of_node_capacity_samples
 WHERE node_id = ? AND sample_ms >= ? AND sample_ms < ? AND sample_ms >= 1000*` + capacityFloorSQL + `
 UNION ALL
 SELECT DISTINCT CAST(-1 AS BIGINT) AS sample_id, node_id, boundary_hour*1000 AS sample_ms, CAST(0 AS DOUBLE PRECISION) AS cpu,
  CAST(0 AS BIGINT) AS ram, CAST(0 AS BIGINT) AS ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes
 FROM of_node_capacity_boundaries WHERE node_id=? AND boundary_hour IN (
  SELECT max(boundary_hour) FROM of_node_capacity_boundaries WHERE node_id=? AND boundary_hour<=?
 ) AND NOT EXISTS (SELECT 1 FROM predecessor) AND NOT EXISTS (
 SELECT 1 FROM of_node_capacity_hours WHERE node_id=? AND baseline AND hour*1000<?
 AND hour>=(SELECT max(boundary_hour) FROM of_node_capacity_boundaries WHERE node_id=? AND boundary_hour<=?)
 )
) AS capacity_window ORDER BY ` + pendingCapacityValues

type capacityWindowRows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close() error
}

func readCapacityHourInputs(node string, hour time.Time, open func(...any) (capacityWindowRows, error)) (*m.CapacityHour, error) {
	hour = hour.UTC()
	if node == "" || hour.IsZero() || !hour.Equal(hour.Truncate(time.Hour)) {
		return nil, errors.New("capacity fold requires a node and a UTC hour")
	}
	rows, err := open(node, hour.UnixMilli(), node, hour.UnixMilli(), node, node, hour.UnixMilli(), hour.Add(time.Hour).UnixMilli(), node, node, hour.Unix(), node, hour.UnixMilli(), node, hour.Unix())
	if err != nil {
		return nil, fmt.Errorf("read capacity inputs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var prev *m.NodeMetricSnapshot
	for rows.Next() {
		r, e := scanCapacityInput(rows)
		if e != nil {
			return nil, e
		}
		if r.ID == ^uint64(0) {
			if prev != nil {
				return nil, errors.New("conflicting retention endpoints for capacity window")
			}
			// A retention anchor precedes the first real sample, even at
			// the exact hour boundary. It contributes no gauge reading.
			r.CapturedAt = hour.Add(-time.Nanosecond)
			prev = &r
			continue
		}
		if r.CapturedAt.Before(hour) {
			switch {
			case prev == nil:
				prev = &r
			case prev.ID == 0 && r.ID == 0:
				prev.MergeCapacityCounters(r)
			default:
				return nil, errors.New("conflicting predecessor snapshots for capacity window")
			}
			continue
		}
		return m.ReduceCapacityHour(node, hour, prev, func(yield func(m.NodeMetricSnapshot, error) bool) {
			yieldCapacityInputs(rows, r, yield)
		})
	}
	return nil, rows.Err()
}

func (s *gormLogStore) ReadCapacityHourInputs(ctx context.Context, node string, hour time.Time) (*m.CapacityHour, error) {
	if f, ok, e := extendLegacyCapacity(ctx, s, node, hour); ok || e != nil {
		return f, e
	}
	return readCapacityHourInputs(node, hour, func(args ...any) (capacityWindowRows, error) {
		return s.db.WithContext(ctx).Raw(capacityWindowSQL, args...).Rows()
	})
}

func (s *clickhouseLogStore) ReadCapacityHourInputs(ctx context.Context, node string, hour time.Time) (*m.CapacityHour, error) {
	if f, ok, e := extendLegacyCapacity(ctx, s, node, hour); ok || e != nil {
		return f, e
	}
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	return readCapacityHourInputs(node, hour, func(args ...any) (capacityWindowRows, error) {
		return conn.Query(ctx, capacityWindowSQL+chExactReadSettings, args...)
	})
}

// 回填只读取已选节点的一小时现存原始数据，给升级前已有的行补同一持久投影。
// 本函数既不删除源明细也不授予覆盖完整性；旧 ClickHouse 汇总单独迁移，不能靠此查询冲掉。
// SQLite/PG 冲突忽略相同投影。CH 合并前 reducer 按稳定原始键识别重复，相异内容直接报错。
const capacityBackfillSQL = `INSERT INTO of_node_capacity_samples (node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes)
 SELECT node_id, sample_ms, sample_id, cpu, ram, ram_total, net_total_down, net_total_up, disk_read_bytes, disk_write_bytes
 FROM of_node_capacity_raw_input_projection WHERE node_id = ? AND raw_time >= ? AND raw_time < ? AND sample_ms >= 1000*` + capacityFloorSQL

func capacityBounds(node string, hour time.Time) ([]any, error) {
	h := hour.UTC()
	if node == "" || h.IsZero() || !h.Equal(h.Truncate(time.Hour)) {
		return nil, errors.New("capacity backfill requires a node and a UTC hour")
	}
	return []any{node, h, h.Add(time.Hour)}, nil
}

func (s *gormLogStore) BackfillCapacityHourInputs(ctx context.Context, node string, hour time.Time) error {
	if e := s.ensureWritable(ctx); e != nil {
		return e
	}
	args, e := capacityBounds(node, hour)
	if e != nil {
		return e
	}
	return s.db.WithContext(ctx).Exec(capacityBackfillSQL+" ON CONFLICT DO NOTHING", args...).Error
}
func (s *clickhouseLogStore) BackfillCapacityHourInputs(ctx context.Context, node string, hour time.Time) error {
	if e := s.ensureWritable(ctx); e != nil {
		return e
	}
	args, e := capacityBounds(node, hour)
	if e != nil {
		return e
	}
	conn, e := chConn()
	if e != nil {
		return e
	}
	return conn.Exec(ctx, capacityBackfillSQL, args...)
}

func scanCapacityInput(rows capacityWindowRows) (m.NodeMetricSnapshot, error) {

	var r m.NodeMetricSnapshot
	var epochMS, id int64
	e := rows.Scan(&id, &r.NodeID, &epochMS, &r.CPUUsagePercent, &r.MemoryUsedBytes, &r.MemoryTotalBytes, &r.NetworkRxBytes, &r.NetworkTxBytes, &r.DiskReadBytes, &r.DiskWriteBytes)
	if e == nil && id < -1 {
		return r, errors.New("negative capacity input identity")
	}
	// -1 is a structural retention boundary, while 0 is a legitimate natural source identity.
	r.CapacityNaturalIdentity = id == 0
	if id < 0 {
		r.ID = ^uint64(0)
	} else {
		r.ID = uint64(id)
	}
	r.CapturedAt = time.UnixMilli(epochMS).UTC()
	return r, e

}

func yieldCapacityInputs(rows capacityWindowRows, r m.NodeMetricSnapshot, yield func(m.NodeMetricSnapshot, error) bool) {
	if !yield(r, nil) {
		return
	}
	for rows.Next() {
		v, e := scanCapacityInput(rows)
		if !yield(v, e) || e != nil {
			return
		}
	}
	if e := rows.Err(); e != nil {
		yield(m.NodeMetricSnapshot{}, e)
	}
}
