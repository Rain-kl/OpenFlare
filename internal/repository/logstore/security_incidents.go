// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"

	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// Microsecond precision matters for both the exclusive 300-second gap and the
// drill-down's exclusive upper bound. SQLite stores a variable-width fraction.
func incidentEpoch(pg bool) string {
	if pg {
		return "CAST(EXTRACT(EPOCH FROM logged_at) * 1000000 AS BIGINT)"
	}
	return epochSQLSQLite("logged_at") + " * 1000000 + CASE WHEN substr(logged_at,20,1)='.' THEN CAST(substr(substr(logged_at,21,length(substr(logged_at,21))-length(ltrim(substr(logged_at,21),'0123456789'))) || '000000',1,6) AS INTEGER) ELSE 0 END"
}

// A two-row MIN is the predecessor or the current instant for the first row.
// Starting at zero avoids sentinel dates. Computing the running sum in a
// separate stage keeps window functions unnested on all three engines.
func incidentStatement(q model.IncidentQuery, epoch string, d nodeAccessLogFilterDialect) (string, []any) {
	where, args := buildNodeAccessLogFilterWithDialect(m.NodeAccessLogFilter{WAFAction: allSecurityHits, Since: q.Since, Until: q.Until}, d)
	state := ""
	switch q.State {
	case "ongoing":
		state = " WHERE last_us > ?"
		args = append(args, q.ActiveSince.UnixMicro())
	case "ended":
		state = " WHERE last_us <= ?"
		args = append(args, q.ActiveSince.UnixMicro())
	}
	sql := fmt.Sprintf(`WITH hits AS (
 SELECT site_route_id,host,remote_addr,region,id,waf_action,detection_count,detections_truncated,%s AS stamp
 FROM %s WHERE %s AND host <> '' AND remote_addr <> ''
 ), with_previous AS (
 SELECT *,MIN(stamp) OVER (PARTITION BY site_route_id,host,remote_addr ORDER BY stamp,id ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) AS previous_stamp FROM hits
 ), marked AS (
 SELECT *,SUM(CASE WHEN stamp-previous_stamp >= %d THEN 1 ELSE 0 END) OVER (
 PARTITION BY site_route_id,host,remote_addr ORDER BY stamp,id ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS sequence_no FROM with_previous
 ), incidents AS (
 SELECT site_route_id,host,remote_addr,CASE WHEN MIN(region)=MAX(region) THEN MIN(region) ELSE '' END AS region_label,
 MIN(stamp) AS first_us,MAX(stamp) AS last_us,COUNT(*) AS requests,
 COUNT(CASE WHEN waf_action='blocked' THEN 1 END) AS blocked,
 SUM(detection_count) AS event_count,MAX(detections_truncated) AS truncated
 FROM marked GROUP BY site_route_id,host,remote_addr,sequence_no
 )
 SELECT site_route_id,host,remote_addr,region_label AS region,first_us,last_us,requests,blocked,event_count AS detection_count,truncated
 FROM incidents%s ORDER BY last_us DESC,site_route_id,host,remote_addr,first_us LIMIT ? OFFSET ?`, epoch, (m.NodeAccessLog{}).TableName(), where, model.IncidentGap.Microseconds(), state)
	return sql, append(args, q.PageSize+1, q.Page*q.PageSize)
}

func (s *gormLogStore) SecurityIncidents(ctx context.Context, q model.IncidentQuery) ([]model.SecurityIncident, error) {
	pg := isPostgresDialect(s.db)
	if pg {
		q.Since = ceilLogMicrosecond(q.Since)
		q.Until = ceilLogMicrosecond(q.Until)
	}
	sql, args := incidentStatement(q, incidentEpoch(pg), gormNodeAccessLogFilterDialect)
	var out []model.SecurityIncident
	err := s.db.WithContext(ctx).Raw(sql, args...).Scan(&out).Error
	return out, err
}

func (s *clickhouseLogStore) SecurityIncidents(ctx context.Context, q model.IncidentQuery) ([]model.SecurityIncident, error) {
	conn, err := chConn()
	if err != nil {
		return nil, err
	}
	sql, args := incidentStatement(q, "toUnixTimestamp64Micro(logged_at)", chNodeAccessLogFilterDialect)
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []model.SecurityIncident
	for rows.Next() {
		var r model.SecurityIncident
		var requests, blocked uint64
		var truncated int16
		if err = rows.Scan(&r.SiteRouteID, &r.Host, &r.RemoteAddr, &r.Region, &r.FirstUs, &r.LastUs, &requests, &blocked, &r.DetectionCount, &truncated); err != nil {
			return nil, err
		}
		r.Requests = safeInt64Count(requests)
		r.Blocked = safeInt64Count(blocked)
		r.Truncated = int64(truncated)
		out = append(out, r)
	}
	return out, rows.Err()
}
