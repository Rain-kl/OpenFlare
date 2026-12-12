// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// 输入冻结/独占是调用方前提。revision 必须属于该写者本次已预留的不可复用代际。
// 这里只负责局部重算，不借用全局配置键模拟调用者手里的锁。
type capacityPublisher interface {
	ListCapacityFacts(context.Context, int64, *m.CapacityHourKey, int) ([]m.CapacityHour, error)
	ReadCapacityHourInputs(context.Context, string, time.Time) (*m.CapacityHour, error)
	PutCapacityFacts(context.Context, []m.CapacityHour) error
}

const nextCapacityInputSQL = "SELECT sample_ms FROM of_node_capacity_samples WHERE node_id = ? AND sample_ms >= ? AND sample_ms>=1000*" + capacityFloorSQL + " ORDER BY sample_ms, sample_id LIMIT 1"

func publishFrozenCapacity(ctx context.Context, store capacityPublisher, touched []m.CapacityHourKey, rev int64, next func(m.CapacityHourKey) (*m.CapacityHourKey, error)) error {
	if len(touched) == 0 {
		return nil
	}
	if rev <= 0 {
		return errors.New("capacity writer revision must be positive")
	}
	toFold, err := affectedCapacityHours(touched, next)
	if err != nil {
		return err
	}
	var staleFloor int64
	pending := make([]m.CapacityHour, 0, len(toFold))
	for _, key := range slices.SortedFunc(maps.Keys(toFold), capacityKeyCmp) {
		if e := ctx.Err(); e != nil {
			return e
		}
		f, e := store.ReadCapacityHourInputs(ctx, key.NodeID, time.Unix(key.Hour, 0).UTC())
		if e != nil {
			return e
		}
		if f == nil {
			return fmt.Errorf("capacity input missing in expected hour %d", key.Hour)
		}
		prior := key
		prior.Hour--
		existing, e := store.ListCapacityFacts(ctx, key.Hour, &prior, 1)
		if e != nil {
			return e
		}
		if len(existing) > 0 && existing[0].Key() == key {
			old := existing[0]
			if old.SourceAlgorithm != f.SourceAlgorithm {
				return fmt.Errorf("retained legacy capacity in hour %d: refusing to replace opaque history", key.Hour)
			}
			oldRev := old.Revision
			old.Revision = 0
			// An older in-flight server write may still arrive. Even when totals
			// already match, persist a newer fence before acknowledging inputs.
			if oldRev >= rev {
				if oldRev == rev && reflect.DeepEqual(old, *f) {
					continue
				}
				staleFloor = max(staleFloor, oldRev)
				continue
			}
		}
		f.Revision = rev
		pending = append(pending, *f)
	}
	if staleFloor != 0 {
		return &capacityRevisionConflict{staleFloor}
	}
	// All touched and following buckets pass preflight before the first write.
	return store.PutCapacityFacts(ctx, pending)
}

func nextCapacityHour(key m.CapacityHourKey, open func(...any) (capacityWindowRows, error)) (*m.CapacityHourKey, error) {
	rows, e := open(key.NodeID, (key.Hour+3600)*millisPerSecond)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var ms int64
	if e = rows.Scan(&ms); e != nil {
		return nil, e
	}
	return &m.CapacityHourKey{NodeID: key.NodeID, Hour: time.UnixMilli(ms).UTC().Truncate(time.Hour).Unix()}, nil
}

func (s *gormLogStore) PublishFrozenCapacityHours(ctx context.Context, touched []m.CapacityHourKey, rev int64) error {
	return publishFrozenCapacity(ctx, s, touched, rev, func(key m.CapacityHourKey) (*m.CapacityHourKey, error) {
		return nextCapacityHour(key, func(args ...any) (capacityWindowRows, error) {
			return s.db.WithContext(ctx).Raw(nextCapacityInputSQL, args...).Rows()
		})
	})
}
func (s *clickhouseLogStore) PublishFrozenCapacityHours(ctx context.Context, touched []m.CapacityHourKey, rev int64) error {
	conn, e := chConn()
	if e != nil {
		return e
	}
	return publishFrozenCapacity(ctx, s, touched, rev, func(key m.CapacityHourKey) (*m.CapacityHourKey, error) {
		return nextCapacityHour(key, func(args ...any) (capacityWindowRows, error) {
			return conn.Query(ctx, nextCapacityInputSQL+chExactReadSettings, args...)
		})
	})
}

func affectedCapacityHours(touched []m.CapacityHourKey, next func(m.CapacityHourKey) (*m.CapacityHourKey, error)) (map[m.CapacityHourKey]struct{}, error) {
	toFold := make(map[m.CapacityHourKey]struct{}, len(touched))
	for _, key := range touched {
		if key.NodeID == "" || key.Hour < 0 || key.Hour > 253402297200 || key.Hour%3600 != 0 {
			return nil, errors.New("invalid capacity publication key")
		}
		toFold[key] = struct{}{}
	}
	changed := slices.SortedFunc(maps.Keys(toFold), capacityKeyCmp)
	for _, key := range changed {
		if _, ok := toFold[m.CapacityHourKey{NodeID: key.NodeID, Hour: key.Hour + 3600}]; ok {
			continue
		}
		subsequent, e := next(key)
		if e != nil {
			return nil, e
		}
		if subsequent != nil {
			toFold[*subsequent] = struct{}{}
		}
	}
	return toFold, nil
}
