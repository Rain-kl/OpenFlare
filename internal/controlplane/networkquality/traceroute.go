// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package networkquality

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// CreateOpenFlareTracerouteRecord persists a traceroute result record.
func CreateOpenFlareTracerouteRecord(ctx context.Context, record *model.OpenFlareTracerouteRecord) error {
	return store.CreateOpenFlareTracerouteRecord(ctx, record)
}

// ListOpenFlareTracerouteRecords returns filtered paginated traceroute history records.
func ListOpenFlareTracerouteRecords(ctx context.Context, query model.TracerouteRecordQuery) ([]*model.OpenFlareTracerouteRecord, int64, error) {
	return store.ListOpenFlareTracerouteRecords(ctx, query)
}

// ListRecentOpenFlareTracerouteRecordsSince returns recent traceroute records since cutoff for matrix rollup.
func ListRecentOpenFlareTracerouteRecordsSince(ctx context.Context, since time.Time, limit int) ([]*model.OpenFlareTracerouteRecord, error) {
	return store.ListRecentOpenFlareTracerouteRecordsSince(ctx, since, limit)
}
