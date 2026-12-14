// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const capacityFloorSQL = "(SELECT coalesce(max(keep_from_hour),0) FROM of_node_capacity_retention)"

const capacityAnchorPage = 128
const capacityLifetime = 30 * 24 * time.Hour
const capacityBoundaryTable = "of_node_capacity_boundaries"
const capacityAnchorColumns = "node_id,boundary_hour,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes"

type capacityAnchor struct {
	Node  string `gorm:"column:node_id"`
	Hour  int64  `gorm:"column:boundary_hour"`
	Rx    int64  `gorm:"column:net_total_down"`
	Tx    int64  `gorm:"column:net_total_up"`
	Read  int64  `gorm:"column:disk_read_bytes"`
	Write int64  `gorm:"column:disk_write_bytes"`
}

// Compute only the most recent pre-boundary endpoint of each node with retained
// observations. A previous carry can survive an idle period without preserving
// the original sample's time, identity or measurements. Include an anchor from
// a previous interrupted run; two different candidates are a hard conflict.
const capacityAnchorsSQL = `WITH retained AS (
 SELECT DISTINCT node_id FROM of_node_capacity_samples WHERE node_id>? AND sample_ms>=? ORDER BY node_id LIMIT ?
), older AS (
 SELECT DISTINCT node_id,sample_ms,sample_id,cpu,ram,ram_total,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes
 FROM of_node_capacity_samples WHERE sample_ms<? AND sample_ms>=1000*` + capacityFloorSQL + ` AND node_id IN (SELECT node_id FROM retained)
 UNION ALL
 SELECT DISTINCT node_id,boundary_hour*1000,CAST(-1 AS BIGINT),CAST(0 AS DOUBLE PRECISION),CAST(0 AS BIGINT),CAST(0 AS BIGINT),net_total_down,net_total_up,disk_read_bytes,disk_write_bytes
 FROM of_node_capacity_boundaries WHERE boundary_hour<? AND node_id IN (SELECT node_id FROM retained)
), ranked AS (
 SELECT *,dense_rank() OVER(PARTITION BY node_id ORDER BY sample_ms DESC,sample_id DESC) AS rnk FROM older
), barriers AS (
 SELECT node_id,(max(hour)+3600)*1000 AS min_known_ms FROM of_node_capacity_hours
 WHERE baseline AND hour<? AND node_id IN (SELECT node_id FROM retained) GROUP BY node_id
), candidates AS (
 SELECT node_id,max(net_total_down) AS rx,max(net_total_up) AS tx,max(disk_read_bytes) AS rd,max(disk_write_bytes) AS wr,
 CASE WHEN max(sample_id)=0 THEN 1 ELSE count(*) END AS variants
 FROM ranked LEFT JOIN barriers USING(node_id) WHERE rnk=1 AND sample_ms>=coalesce(min_known_ms,0) GROUP BY node_id
 UNION ALL
 SELECT DISTINCT node_id,net_total_down,net_total_up,disk_read_bytes,disk_write_bytes,1
 FROM of_node_capacity_boundaries WHERE boundary_hour=? AND node_id IN (SELECT node_id FROM retained)
), checked AS (
SELECT node_id,min(rx) AS rx_value,min(tx) AS tx_value,min(rd) AS rd_value,min(wr) AS wr_value,1 AS found,
 CASE WHEN max(variants)>1 OR min(rx)<>max(rx) OR min(tx)<>max(tx) OR min(rd)<>max(rd) OR min(wr)<>max(wr)
 THEN CAST(1 AS BIGINT) ELSE CAST(0 AS BIGINT) END AS conflicted
FROM candidates GROUP BY node_id
)
SELECT retained.node_id,coalesce(rx_value,0),coalesce(tx_value,0),coalesce(rd_value,0),coalesce(wr_value,0),
 CASE WHEN coalesce(found,0)=0 THEN CAST(-1 AS BIGINT) ELSE conflicted END
FROM retained LEFT JOIN checked USING(node_id) ORDER BY retained.node_id`

func walkCapacityAnchors(ctx context.Context, cut int64, query func(...any) (capacityWindowRows, error), write func([]capacityAnchor) error) error {
	const pageSize = capacityAnchorPage
	after := ""
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		rows, e := query(after, cut*millisPerSecond, pageSize, cut*millisPerSecond, cut, cut, cut)
		if e != nil {
			return e
		}
		visited := 0
		page, err := func() ([]capacityAnchor, error) {
			defer func() { _ = rows.Close() }()
			result := make([]capacityAnchor, 0, pageSize)
			for rows.Next() {
				var a capacityAnchor
				var conflict int64
				if e := rows.Scan(&a.Node, &a.Rx, &a.Tx, &a.Read, &a.Write, &conflict); e != nil {
					return nil, e
				}
				if conflict > 0 || a.Node <= after {
					return nil, errors.New("ambiguous retention boundary; capacity expiry refused")
				}
				after = a.Node
				visited++
				if conflict == -1 {
					continue
				}
				a.Hour = cut
				result = append(result, a)
			}
			return result, rows.Err()
		}()
		if err != nil {
			return err
		}
		if write != nil && len(page) > 0 {
			if e = write(page); e != nil {
				return e
			}
		}
		if visited < pageSize {
			return nil
		}
	}
}

// 锁定窗口时钟；小时起点 + 30 天恰好到达时到期，最早保留整小时不依赖服务器时区。
func retainCapacityFrom(now time.Time) (int64, error) {
	if now.IsZero() {
		return 0, errors.New("missing frozen capacity retention clock")
	}
	cutoff := now.UTC().Add(-capacityLifetime).Truncate(time.Hour).Add(time.Hour).Unix()
	if cutoff < 0 || cutoff > 253402297200 {
		return 0, errors.New("capacity retention clock outside portable range")
	}
	return cutoff, nil
}

type capacityExpiryTable struct {
	name, field string
	scale       int64
}

var capacityExpiryTables = []capacityExpiryTable{{"of_node_capacity_samples", "sample_ms", 1000}, {"of_node_capacity_hours", "hour", 1}, {capacityBoundaryTable, "boundary_hour", 1}}

func (s *gormLogStore) PruneFrozenCapacityAt(ctx context.Context, now time.Time) error {
	cutoff, e := retainCapacityFrom(now)
	if e != nil {
		return e
	}
	if e = s.ensureWritable(ctx); e != nil {
		return e
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var old int64
		if err := tx.Raw("SELECT " + capacityFloorSQL).Scan(&old).Error; err != nil {
			return err
		}
		if cutoff < old {
			return errors.New("capacity retention cutoff cannot move backwards")
		}
		q := func(args ...any) (capacityWindowRows, error) { return tx.Raw(capacityAnchorsSQL, args...).Rows() }
		// Rollback also protects prior anchor pages on any unresolved input.
		e := walkCapacityAnchors(ctx, cutoff, q, func(a []capacityAnchor) error {
			return tx.Table(capacityBoundaryTable).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(a, capacityAnchorPage).Error
		})
		if e != nil {
			return e
		}
		if cutoff > old {
			if e = tx.Exec("INSERT INTO of_node_capacity_retention(singleton,keep_from_hour) VALUES (1,?) ON CONFLICT(singleton) DO UPDATE SET keep_from_hour=excluded.keep_from_hour WHERE of_node_capacity_retention.keep_from_hour < excluded.keep_from_hour", cutoff).Error; e != nil {
				return e
			}
		}
		for _, tab := range capacityExpiryTables {
			if e = tx.Exec("DELETE FROM "+tab.name+" WHERE "+tab.field+" < ?", cutoff*tab.scale).Error; e != nil {
				return e
			}
		}
		return nil
	})
}

func (s *clickhouseLogStore) PruneFrozenCapacityAt(ctx context.Context, now time.Time) error {
	cutoff, e := retainCapacityFrom(now)
	if e != nil {
		return e
	}
	if e = s.ensureWritable(ctx); e != nil {
		return e
	}
	conn, e := chConn()
	if e != nil {
		return e
	}
	var old int64
	if e = conn.QueryRow(ctx, "SELECT "+capacityFloorSQL).Scan(&old); e != nil {
		return e
	}
	if cutoff < old {
		return errors.New("capacity retention cutoff cannot move backwards")
	}
	q := func(args ...any) (capacityWindowRows, error) { return conn.Query(ctx, capacityAnchorsSQL, args...) }
	if e = walkCapacityAnchors(ctx, cutoff, q, nil); e != nil {
		return e
	}
	if e = walkCapacityAnchors(ctx, cutoff, q, func(a []capacityAnchor) error {
		return chBatchInsert(ctx, s, "INSERT INTO "+capacityBoundaryTable+" ("+capacityAnchorColumns+")", len(a), func(b driver.Batch, _ time.Time) error {
			for _, r := range a {
				if e := b.Append(r.Node, r.Hour, r.Rx, r.Tx, r.Read, r.Write); e != nil {
					return e
				}
			}
			return nil
		})
	}); e != nil {
		return e
	}
	// Publish a high-water mark only after every surviving boundary is durable.
	// Earlier server operations may still arrive: the reader also enforces the floor.
	if cutoff > old {
		if e = conn.Exec(ctx, "INSERT INTO of_node_capacity_retention(singleton,keep_from_hour) VALUES (1,?)", cutoff); e != nil {
			return e
		}
	}
	// A durable carry precedes every mutation. A crash can only leave existing
	// old rows longer, never discard the incoming edge. One mutation per table.
	for _, tab := range capacityExpiryTables {
		if e = conn.Exec(ctx, "ALTER TABLE "+tab.name+" DELETE WHERE "+tab.field+" < ? SETTINGS mutations_sync=1", cutoff*tab.scale); e != nil {
			return fmt.Errorf("expire frozen capacity %s: %w", tab.name, e)
		}
	}
	return nil
}
