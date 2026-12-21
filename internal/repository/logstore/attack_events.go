// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"

	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

const (
	allSecurityHits  = "all"
	wafActionBlocked = "blocked"
)

func appendWAFLogFilter(parts []string, args []any, action string) ([]string, []any) {
	switch action {
	case "none":
		parts = append(parts, "waf_action = ''")
	case allSecurityHits:
		parts = append(parts, "waf_action <> ''")
	case wafActionBlocked, "observed":
		parts = append(parts, "waf_action <> '' AND waf_action = ?")
		args = append(args, action)
	}
	return parts, args
}

func attackEventSQL(bucket, epoch, where string) string {
	return fmt.Sprintf(`SELECT remote_addr, host, %s AS bucket_unix,
		MIN(%s) AS first_unix, MAX(%s) AS last_unix, COUNT(*) AS count
		FROM %s WHERE %s GROUP BY remote_addr, host, bucket_unix`,
		bucket, epoch, epoch, (analyticsmodel.NodeAccessLog{}).TableName(), where)
}

// Count groups before LIMIT/OFFSET. Only a page past the end (or LIMIT 0)
// can be empty without establishing that the total is zero.
const attackEventPageSQL = `SELECT attack_events.*, COUNT(*) OVER () AS total FROM (%s) AS attack_events
 ORDER BY last_unix DESC, remote_addr, host, bucket_unix LIMIT ? OFFSET ?`
const attackEventCountSQL = `SELECT COUNT(*) FROM (%s) AS attack_events`

func (s *gormLogStore) AttackEvents(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]model.OpenFlareAttackEvent, int64, error) {
	where, args := buildNodeAccessLogFilterParts(s.db, toNodeAccessLogFilter(query))
	sql := attackEventSQL(timeBucketSQL(s.db, "logged_at", bucketSeconds), epochSQL(s.db, "logged_at"), where)
	db := s.db.WithContext(ctx)
	page := db.Raw(fmt.Sprintf(attackEventPageSQL, sql), append(args, query.PageSize, query.Page*query.PageSize)...)
	events, total, err := scanAttackEvents(page.Rows())
	if err == nil && len(events) == 0 && (query.Page > 0 || query.PageSize == 0) {
		err = db.Raw(fmt.Sprintf(attackEventCountSQL, sql), args...).Scan(&total).Error
	}
	return events, total, err
}

func (s *clickhouseLogStore) AttackEvents(ctx context.Context, query model.OpenFlareAccessLogQuery, bucketSeconds int64) ([]model.OpenFlareAttackEvent, int64, error) {
	conn, err := chConn()
	if err != nil {
		return nil, 0, err
	}
	where, args := buildCHNodeAccessLogFilterClause(toNodeAccessLogFilter(query))
	sql := attackEventSQL(chNodeAccessLogBucketEpochExpr(bucketSeconds), chNodeAccessLogEpochExpr(), where)
	page := fmt.Sprintf(attackEventPageSQL, sql)
	events, total, err := scanAttackEvents(conn.Query(ctx, page, append(args, query.PageSize, query.Page*query.PageSize)...))
	if err == nil && len(events) == 0 && (query.Page > 0 || query.PageSize == 0) {
		total, err = countClickHouseRows(ctx, conn, fmt.Sprintf(attackEventCountSQL, sql), args)
	}
	return events, total, err
}

func scanAttackEvents(rows logRows, err error) ([]model.OpenFlareAttackEvent, int64, error) {
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	events := make([]model.OpenFlareAttackEvent, 0)
	var total uint64
	for rows.Next() {
		var event model.OpenFlareAttackEvent
		var count uint64
		if err := rows.Scan(&event.RemoteAddr, &event.Host, &event.BucketUnix, &event.FirstUnix, &event.LastUnix, &count, &total); err != nil {
			return nil, 0, err
		}
		event.Count = safeInt64Count(count)
		events = append(events, event)
	}
	return events, safeInt64Count(total), rows.Err()
}
