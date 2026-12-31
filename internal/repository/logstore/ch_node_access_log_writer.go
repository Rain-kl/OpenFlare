// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// BatchInsertNodeAccessLogs 是 batchwriter flush 目标：CH 原生批量写入。
func (s *clickhouseLogStore) BatchInsertNodeAccessLogs(ctx context.Context, logs []analyticsmodel.NodeAccessLog) error {
	return s.insertNodeAccessLogs(ctx, logs, false)
}

func (s *clickhouseLogStore) ImportNodeAccessLogs(ctx context.Context, logs []analyticsmodel.NodeAccessLog) error {
	return withHourMigration(ctx, func(ctx context.Context) error { return s.insertNodeAccessLogs(ctx, logs, true) })
}

func (s *clickhouseLogStore) insertNodeAccessLogs(ctx context.Context, logs []analyticsmodel.NodeAccessLog, imported bool) error {
	for i := range logs {
		if logs[i].ID == 0 {
			if imported {
				return fmt.Errorf("access log import requires a stored ID")
			}
			logs[i].ID = idgen.NextUint64ID()
		}
	}
	events, err := bindRequestEvents(logs)
	if err != nil {
		return err
	}
	// Write children first. A failed child write cannot create an apparently
	// complete request or feed the hourly counter. An uncertain result still
	// requires reconciliation before retry; the tables are not transactional.
	if err := s.insertRequestEvents(ctx, events); err != nil {
		if errors.Is(err, ErrMigrating) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrRequestCommitUnknown, err)
	}
	err = s.insertRequestRows(ctx, logs, imported)
	if err != nil && len(events) > 0 {
		return fmt.Errorf("%w: %w", ErrRequestCommitUnknown, err)
	}
	return err
}

func (s *clickhouseLogStore) insertRequestRows(ctx context.Context, logs []analyticsmodel.NodeAccessLog, imported bool) error {
	query := analyticsmodel.NodeAccessLog{}.BatchInsertSQL()
	if imported {
		query = strings.TrimSuffix(query, ")") + ",rollup_input)"
	}
	return chBatchInsert(ctx, s, query, len(logs), func(batch driver.Batch, now time.Time) error {
		// Append consumes the arguments synchronously, so only the current row needs storage.
		const rowCapacity = 37 // 36 request fields plus rollup_input on import
		row := make([]any, 0, rowCapacity)
		for i := range logs {
			logItem := &logs[i]
			createdAt := logItem.CreatedAt
			if createdAt.IsZero() {
				createdAt = now
			}
			row = append(row[:0],
				logItem.ID,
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
				logItem.DetectionCount,
				logItem.DetectionsTruncated,
				logItem.DetailState,
				logItem.HTTPMethod,
				logItem.OriginTCPRTTUs,
				logItem.ErrorReason,
				logItem.ErrorOrigin,
				logItem.OriginAttempts,
				logItem.CacheReason,
				logItem.OriginFetched,
				logItem.OriginBytes,
			)
			if imported {
				row = append(row, uint8(0))
			}
			if err := batch.Append(row...); err != nil {
				return fmt.Errorf("append node access log to batch: %w", err)
			}
		}
		return nil
	})
}
