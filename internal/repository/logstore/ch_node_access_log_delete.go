// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"time"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseLogStore) DeleteAll(ctx context.Context) (int64, error) {
	return s.chTruncateTable(ctx, analyticsmodel.NodeAccessLog{}.TableName())
}

func (s *clickhouseLogStore) DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.chDeleteMatching(ctx, analyticsmodel.NodeAccessLog{}.TableName(), "logged_at < "+chLogTimeParam, chLogTimeBoundary(cutoff))
}

func (s *clickhouseLogStore) DeleteByNodeBefore(ctx context.Context, nodeID string, cutoff time.Time) (int64, error) {
	return s.chDeleteMatching(ctx, analyticsmodel.NodeAccessLog{}.TableName(), "node_id = ? AND logged_at < "+chLogTimeParam, nodeID, chLogTimeBoundary(cutoff))
}
