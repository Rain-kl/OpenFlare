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
	return s.insertNodeAccessLogs(ctx, logs, false)
}

func (s *clickhouseLogStore) ImportNodeAccessLogs(ctx context.Context, logs []analyticsmodel.NodeAccessLog) error {
	return withHourMigration(ctx, func(ctx context.Context) error { return s.insertNodeAccessLogs(ctx, logs, true) })
}

func (s *clickhouseLogStore) insertNodeAccessLogs(ctx context.Context, logs []analyticsmodel.NodeAccessLog, imported bool) error {
	query := analyticsmodel.NodeAccessLog{}.BatchInsertSQL()
	if imported {
		query = strings.TrimSuffix(query, ")") + ",rollup_input)"
	}
	return chBatchInsert(ctx, s, query, len(logs), func(batch driver.Batch, now time.Time) error {
		for _, logItem := range logs {
			id := logItem.ID
			if imported && id == 0 {
				return fmt.Errorf("access log import requires a stored ID")
			}
			if id == 0 {
				id = idgen.NextUint64ID()
			}
			createdAt := logItem.CreatedAt
			if createdAt.IsZero() {
				createdAt = now
			}
			v := []any{
				id,
				logItem.NodeID,
				logTimestamp(logItem.LoggedAt),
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
				logTimestamp(createdAt),
				logItem.WAFAction,
				logItem.WAFAudit,
				logItem.ClientASN,
				logItem.TCPRTTUs,
				logItem.RequestID,
				logItem.StartedAtUnixUs,
				logItem.PeerAddr,
				logItem.ClientIPSource,
				logItem.SiteRouteID,
				logItem.SiteReleaseSequence,
				logItem.SitePayloadChecksum,
			}
			if imported {
				v = append(v, uint8(0))
			}
			if err := batch.Append(v...); err != nil {
				return fmt.Errorf("append node access log to batch: %w", err)
			}
		}
		return nil
	})
}
