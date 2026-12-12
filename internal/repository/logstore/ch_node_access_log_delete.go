// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"time"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseLogStore) DeleteAll(ctx context.Context) (int64, error) {
	if _, err := s.chTruncateTable(ctx, analyticsmodel.TemporalEvidence{}.TableName()); err != nil {
		return 0, err
	}
	if _, err := s.chTruncateTable(ctx, analyticsmodel.RequestDetail{}.TableName()); err != nil {
		return 0, err
	}
	count, err := s.chTruncateTable(ctx, analyticsmodel.NodeAccessLog{}.TableName())
	if err != nil {
		return 0, err
	}
	_, err = s.chTruncateTable(ctx, analyticsmodel.RequestSecurityEvent{}.TableName())
	return count, err
}

func (s *clickhouseLogStore) DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.deleteRequestFacts(ctx, "logged_at < "+chLogTimeParam, chLogTimeBoundary(cutoff))
}

func (s *clickhouseLogStore) DeleteByNodeBefore(ctx context.Context, nodeID string, cutoff time.Time) (int64, error) {
	return s.deleteRequestFacts(ctx, "node_id = ? AND logged_at < "+chLogTimeParam, nodeID, chLogTimeBoundary(cutoff))
}

func (s *clickhouseLogStore) deleteRequestFacts(ctx context.Context, condition string, args ...any) (int64, error) {
	if _, err := s.chDeleteMatching(ctx, analyticsmodel.TemporalEvidence{}.TableName(), condition, args...); err != nil {
		return 0, err
	}
	if _, err := s.chDeleteMatching(ctx, analyticsmodel.RequestDetail{}.TableName(), condition, args...); err != nil {
		return 0, err
	}
	count, err := s.chDeleteMatching(ctx, analyticsmodel.NodeAccessLog{}.TableName(), condition, args...)
	if err != nil {
		return 0, err
	}
	_, err = s.chDeleteMatching(ctx, analyticsmodel.RequestSecurityEvent{}.TableName(), condition, args...)
	return count, err
}
