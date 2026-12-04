// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package networkquality owns probe scheduling state, AS topology and network quality read models.
package networkquality

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// InsertOpenFlareNetworkQualitySample enqueues an aggregated network quality sample into logstore.
func InsertOpenFlareNetworkQualitySample(ctx context.Context, record *model.OpenFlareNetworkQualitySample) error {
	s, err := logstore.Active(ctx)
	if err != nil {
		return err
	}
	return s.Observability.InsertNetworkQualitySample(ctx, record)
}

// ListOpenFlareNetworkQualitySamplesSince reads recent network quality samples from the active logstore backend.
func ListOpenFlareNetworkQualitySamplesSince(ctx context.Context, since time.Time, limit int) ([]analyticsmodel.NetworkQualitySample, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.Observability.ListNetworkQualitySamplesSince(ctx, since, limit)
}

// ListOpenFlareNetworkQualitySamplesPage reads keyset-paginated recent network quality samples from the active logstore backend.
func ListOpenFlareNetworkQualitySamplesPage(ctx context.Context, since time.Time, beforeTime *time.Time, beforeID uint64, limit int) ([]analyticsmodel.NetworkQualitySample, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.Observability.ListNetworkQualitySamplesPage(ctx, since, beforeTime, beforeID, limit)
}

// UpsertOpenFlareNetworkQualityMatrixBatch atomically upserts 6-tuple quality matrix rows.
func UpsertOpenFlareNetworkQualityMatrixBatch(ctx context.Context, rows []*model.OpenFlareNetworkQualityMatrix) error {
	return store.UpsertOpenFlareNetworkQualityMatrixBatch(ctx, rows)
}

// ReplaceOpenFlareNetworkQualityMatrixSnapshot atomically updates measured matrix rows and clears
// legacy mixed rows (stats_version < 2), persisted predicted rows, and expired rows in a single transaction.
func ReplaceOpenFlareNetworkQualityMatrixSnapshot(ctx context.Context, rows []*model.OpenFlareNetworkQualityMatrix, staleCutoff time.Time) (int64, error) {
	return store.ReplaceOpenFlareNetworkQualityMatrixSnapshot(ctx, rows, staleCutoff)
}

// ListOpenFlareNetworkQualityMatrix returns filtered, paginated network quality matrix entries.
func ListOpenFlareNetworkQualityMatrix(ctx context.Context, query model.NetworkQualityMatrixQuery) ([]*model.OpenFlareNetworkQualityMatrix, int64, error) {
	return store.ListOpenFlareNetworkQualityMatrix(ctx, query)
}

// ListOpenFlareNetworkQualityMatrixMeasured returns measured quality matrix rows for prediction & analysis.
func ListOpenFlareNetworkQualityMatrixMeasured(ctx context.Context) ([]*model.OpenFlareNetworkQualityMatrix, error) {
	return store.ListOpenFlareNetworkQualityMatrixMeasured(ctx)
}

// ListOpenFlareNetworkQualityMatrixByClientASN returns all measured/predicted node quality rows for a client ASN ordered by score.
func ListOpenFlareNetworkQualityMatrixByClientASN(ctx context.Context, clientASN uint32) ([]*model.OpenFlareNetworkQualityMatrix, error) {
	return store.ListOpenFlareNetworkQualityMatrixByClientASN(ctx, clientASN)
}
