// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseLogStore) CheckRequestDetailsEmpty(ctx context.Context) error {
	conn, err := chConn()
	if err != nil {
		return err
	}
	now := time.Now().UnixMicro()
	var live, expired uint64
	if err := conn.QueryRow(ctx, checkDetailsSQL+chExactReadSettings, now, now).Scan(&live, &expired); err != nil {
		return err
	}
	return detailPresence(live, expired)
}

func (s *clickhouseLogStore) BatchInsertRequestDetails(ctx context.Context, rows []m.RequestDetail) error {
	if len(rows) == 0 {
		return nil
	}
	sealed, err := prepareDetailsForStorage(rows)
	if err != nil {
		return err
	}
	err = chBatchInsert(ctx, s, m.RequestDetail{}.BatchInsertSQL(), len(sealed), func(batch driver.Batch, _ time.Time) error {
		for _, r := range sealed {
			if err := batch.Append(r.AccessLogID, r.LoggedAt, r.RequestID, r.NodeID, r.SiteRouteID, r.SiteReleaseSequence, r.SitePayloadChecksum, r.ExpiresAtUnixUs, r.Projection); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return ErrRequestDetailUnavailable
	}
	return nil
}

func (s *clickhouseLogStore) OpenRequestDetail(ctx context.Context, parent *model.OpenFlareAccessLog) (*m.RequestProjection, error) {
	if !detailEligible(parent) {
		return nil, ErrRequestDetailUnavailable
	}
	conn, err := chConn()
	if err != nil {
		return nil, ErrRequestDetailUnavailable
	}
	q := "SELECT " + detailColumns + " FROM of_request_details WHERE access_log_id = ? AND logged_at = " + chLogTimeParam + " LIMIT 2" + chExactReadSettings
	rows, err := conn.Query(ctx, q, time.Now().UnixMicro(), parent.ID, parent.LoggedAt.UnixMicro())
	if err != nil {
		return nil, ErrRequestDetailUnavailable
	}
	defer func() { _ = rows.Close() }()
	var details []m.RequestDetail
	for rows.Next() {
		var r m.RequestDetail
		if err := rows.Scan(&r.AccessLogID, &r.LoggedAt, &r.RequestID, &r.NodeID, &r.SiteRouteID, &r.SiteReleaseSequence, &r.SitePayloadChecksum, &r.ExpiresAtUnixUs, &r.Projection); err != nil {
			return nil, ErrRequestDetailUnavailable
		}
		details = append(details, r)
	}
	if rows.Err() != nil {
		return nil, ErrRequestDetailUnavailable
	}
	return openDetail(parent, details)
}

func (s *clickhouseLogStore) DeleteExpiredRequestDetails(ctx context.Context, now time.Time) (int64, error) {
	return s.chDeleteMatching(ctx, m.RequestDetail{}.TableName(), "expires_at_unix_us <= ?", now.UnixMicro())
}
