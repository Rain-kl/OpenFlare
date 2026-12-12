// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"cmp"
	"context"
	"errors"
	"iter"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// capacityPageReader reads immutable rows in ascending (node_id, hour) order.
// Baseline and visible report are separate roles with the same cursor shape.
type capacityPageReader func(context.Context, int64, *m.CapacityHourKey, int) ([]m.CapacityHour, error)

func capacityKeyCmp(a, b m.CapacityHourKey) int {
	if d := cmp.Compare(a.NodeID, b.NodeID); d != 0 {
		return d
	}
	return cmp.Compare(a.Hour, b.Hour)
}

func capacityPages(ctx context.Context, since int64, read capacityPageReader) iter.Seq2[m.CapacityHour, error] {
	return func(yield func(m.CapacityHour, error) bool) {
		var last *m.CapacityHourKey
		for {
			if err := ctx.Err(); err != nil {
				yield(m.CapacityHour{}, err)
				return
			}
			page, err := read(ctx, since, last, migrationPageSize)
			if err != nil {
				yield(m.CapacityHour{}, err)
				return
			}
			if len(page) > migrationPageSize {
				yield(m.CapacityHour{}, errors.New("oversized capacity cursor page"))
				return
			}
			for _, row := range page {
				if err := row.Validate(); err != nil {
					yield(m.CapacityHour{}, err)
					return
				}
				key := row.Key()
				if key.NodeID == "" || row.Hour < since || (last != nil && capacityKeyCmp(key, *last) <= 0) {
					yield(m.CapacityHour{}, errors.New("invalid capacity cursor order"))
					return
				}
				last = &key
				if !yield(row, nil) {
					return
				}
			}
			if len(page) < migrationPageSize {
				return
			}
		}
	}
}
