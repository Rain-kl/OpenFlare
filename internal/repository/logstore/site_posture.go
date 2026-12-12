// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// One active incident per known route, host and source iff the last hit is
// strictly newer than the silence boundary. No sort of all requests is needed.
func postureStatement(until time.Time, limit int, epoch string, d nodeAccessLogFilterDialect) (string, []any) {
	where, args := buildNodeAccessLogFilterWithDialect(m.NodeAccessLogFilter{WAFAction: allSecurityHits, Since: until.Add(-time.Hour), Until: until}, d)
	sql := fmt.Sprintf(`WITH source_hits AS (
 SELECT site_route_id,host,remote_addr,MAX(%s) AS newest,
 COUNT(CASE WHEN waf_action='blocked' THEN 1 END) AS blocked_hits, COUNT(*) AS hits
 FROM %s WHERE %s AND host <> '' AND remote_addr <> ''
 GROUP BY site_route_id,host,remote_addr
 )
 SELECT site_route_id,MAX(newest) AS last_us,
 COUNT(CASE WHEN newest > ? THEN 1 END) AS ongoing,
 SUM(blocked_hits) AS blocked,SUM(hits) AS requests
 FROM source_hits GROUP BY site_route_id LIMIT ?`, epoch, (m.NodeAccessLog{}).TableName(), where)
	return sql, append(args, until.Add(-model.IncidentGap).UnixMicro(), limit)
}

func (s *gormLogStore) SiteObservations(ctx context.Context, until time.Time, limit int) ([]model.SiteObservations, error) {
	sql, args := postureStatement(until, limit, incidentEpoch(isPostgresDialect(s.db)), gormNodeAccessLogFilterDialect)
	var out []model.SiteObservations
	err := s.db.WithContext(ctx).Raw(sql, args...).Scan(&out).Error
	return out, err
}

func (s *clickhouseLogStore) SiteObservations(ctx context.Context, until time.Time, limit int) ([]model.SiteObservations, error) {
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	sql, args := postureStatement(until, limit, "toUnixTimestamp64Micro(logged_at)", chNodeAccessLogFilterDialect)
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []model.SiteObservations
	for rows.Next() {
		var item model.SiteObservations
		var ongoing, blocked, requests uint64
		if err = rows.Scan(&item.SiteRouteID, &item.LastUs, &ongoing, &blocked, &requests); err != nil {
			return nil, err
		}
		item.Ongoing = safeInt64Count(ongoing)
		item.Blocked = safeInt64Count(blocked)
		item.Requests = safeInt64Count(requests)
		out = append(out, item)
	}
	return out, rows.Err()
}
