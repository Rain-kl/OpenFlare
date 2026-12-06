// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// InsertBatch 节点访问日志写入入口：冻结检查后经 hook 入队（异步），不直接落库。
func (s *clickhouseLogStore) InsertBatch(ctx context.Context, records []*model.OpenFlareAccessLog) error {
	return enqueueNodeAccessLogs(ctx, s.ensureWritable, records)
}

// BatchInsertNodeAccessLogs 是 batchwriter flush 目标：CH 原生批量写入。
func (s *clickhouseLogStore) BatchInsertNodeAccessLogs(ctx context.Context, logs []analyticsmodel.NodeAccessLog) error {
	return chBatchInsert(ctx, s, analyticsmodel.NodeAccessLog{}.BatchInsertSQL(), len(logs), func(batch driver.Batch, now time.Time) error {
		for _, logItem := range logs {
			id := logItem.ID
			if id == 0 {
				id = idgen.NextUint64ID()
			}
			createdAt := logItem.CreatedAt
			if createdAt.IsZero() {
				createdAt = now
			}
			if err := batch.Append(
				id,
				logItem.NodeID,
				logItem.LoggedAt.UTC(),
				strings.TrimSpace(logItem.RemoteAddr),
				logItem.Region,
				logItem.Host,
				logItem.Path,
				strings.TrimSpace(logItem.UserAgent),
				strings.TrimSpace(logItem.CacheStatus),
				logItem.StatusCode,
				logItem.BytesSent,
				logItem.RequestLength,
				logItem.RequestTimeMs,
				createdAt.UTC(),
				logItem.WAFAction,
				logItem.WAFAudit,
				logItem.ClientASN,
				logItem.TCPRTTUs,
			); err != nil {
				return fmt.Errorf("append node access log to batch: %w", err)
			}
		}
		return nil
	})
}
