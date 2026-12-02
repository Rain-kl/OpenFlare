// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package logstore

import (
	"context"
	"fmt"
	"time"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseLogStore) DeleteAll(ctx context.Context) (int64, error) {
	return s.chTruncateTable(ctx, analyticsmodel.NodeAccessLog{}.TableName())
}

func (s *clickhouseLogStore) DeleteBefore(ctx context.Context, _ time.Time) (int64, error) {
	return s.chMaterializeTableTTL(ctx, analyticsmodel.NodeAccessLog{}.TableName(), "logged_at", chTableTTLDaysNodeAccessLogs)
}

func (s *clickhouseLogStore) DeleteByNodeBefore(ctx context.Context, nodeID string, _ time.Time) (int64, error) {
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	conn, err := chConn()
	if err != nil {
		return 0, err
	}
	tableName := analyticsmodel.NodeAccessLog{}.TableName()
	cutoff := tableTTLCutoff(chTableTTLDaysNodeAccessLogs, time.Now())
	return materializeExpiredByTableTTL(
		ctx,
		conn,
		tableName,
		chTableTTLDaysNodeAccessLogs,
		fmt.Sprintf("SELECT count() FROM %s WHERE node_id = ? AND logged_at < ?", tableName),
		[]any{nodeID, cutoff},
	)
}
