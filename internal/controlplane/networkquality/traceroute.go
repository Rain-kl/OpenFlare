// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package networkquality

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/internal/store"
)

// CreateOpenFlareTracerouteRecord persists a traceroute result record.
func CreateOpenFlareTracerouteRecord(ctx context.Context, record *OpenFlareTracerouteRecord) error {
	return store.CreateOpenFlareTracerouteRecord(ctx, record)
}

// ListOpenFlareTracerouteRecords returns filtered paginated traceroute history records.
func ListOpenFlareTracerouteRecords(ctx context.Context, query TracerouteRecordQuery) ([]*OpenFlareTracerouteRecord, int64, error) {
	return store.ListOpenFlareTracerouteRecords(ctx, query)
}

// ListRecentOpenFlareTracerouteRecordsSince returns recent traceroute records since cutoff for matrix rollup.
func ListRecentOpenFlareTracerouteRecordsSince(ctx context.Context, since time.Time, limit int) ([]*OpenFlareTracerouteRecord, error) {
	return store.ListRecentOpenFlareTracerouteRecordsSince(ctx, since, limit)
}
