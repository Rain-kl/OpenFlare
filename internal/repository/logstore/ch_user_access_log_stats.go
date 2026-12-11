// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"fmt"
	"sort"
	"time"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

func (s *clickhouseUserAccessLogStore) GetDailyTrend(ctx context.Context, start time.Time, days int) ([]analyticsmodel.DailyTrend, error) {
	if days < 1 {
		days = 7
	}
	conn, err := chConn()
	if err != nil {
		return nil, err
	}

	tableName := analyticsmodel.UserAccessLog{}.TableName()
	query := fmt.Sprintf(`
		SELECT toString(toDate(created_at, 'UTC')) AS date, count() AS count
		FROM %s
		WHERE created_at >= %s
		GROUP BY date
		ORDER BY date ASC
	`, tableName, chLogTimeParam)

	rows, err := conn.Query(ctx, query, chLogTimeBoundary(start))
	if err != nil {
		return nil, fmt.Errorf("get daily trend: %w", err)
	}
	defer func() { _ = rows.Close() }()

	counts := make(map[string]uint64, days)
	for rows.Next() {
		var (
			date  string
			count uint64
		)
		if err := rows.Scan(&date, &count); err != nil {
			return nil, fmt.Errorf("scan daily trend row: %w", err)
		}
		counts[date] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read daily trend: %w", err)
	}
	return fillDailyTrend(start, days, counts), nil
}

func (s *clickhouseUserAccessLogStore) GetBrowserDistribution(ctx context.Context, startTime time.Time) ([]analyticsmodel.BrowserShare, error) {
	conn, err := chConn()
	if err != nil {
		return nil, err
	}

	tableName := analyticsmodel.UserAccessLog{}.TableName()
	query := fmt.Sprintf(`
		SELECT user_agent, count() AS count
		FROM %s
		WHERE created_at >= %s
		GROUP BY user_agent
		ORDER BY count DESC
		LIMIT ?
	`, tableName, chLogTimeParam)

	rows, err := conn.Query(ctx, query, chLogTimeBoundary(startTime), topUserAgents)
	if err != nil {
		return nil, fmt.Errorf("get browser distribution: %w", err)
	}
	defer func() { _ = rows.Close() }()

	browserCounts := make(map[string]uint64)
	for rows.Next() {
		var (
			userAgent string
			count     uint64
		)
		if err := rows.Scan(&userAgent, &count); err != nil {
			return nil, fmt.Errorf("scan browser distribution row: %w", err)
		}
		browser := analyticsmodel.ParseBrowserName(userAgent)
		browserCounts[browser] += count
	}

	result := make([]analyticsmodel.BrowserShare, 0, len(browserCounts))
	for browser, count := range browserCounts {
		result = append(result, analyticsmodel.BrowserShare{
			Browser: browser,
			Count:   count,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Count > result[j].Count
	})
	return result, nil
}

func (s *clickhouseUserAccessLogStore) GetTopActiveUsers(ctx context.Context, startTime time.Time, limit int) ([]analyticsmodel.TopUser, error) {
	limit = limitOr(limit, defaultTopN)
	conn, err := chConn()
	if err != nil {
		return nil, err
	}

	tableName := analyticsmodel.UserAccessLog{}.TableName()
	query := fmt.Sprintf(`
		SELECT user_id, count() AS count
		FROM %s
		WHERE created_at >= %s AND user_id > 0
		GROUP BY user_id
		ORDER BY count DESC
		LIMIT ?
	`, tableName, chLogTimeParam)

	rows, err := conn.Query(ctx, query, chLogTimeBoundary(startTime), limit)
	if err != nil {
		return nil, fmt.Errorf("get top active users: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var users []analyticsmodel.TopUser
	for rows.Next() {
		var item analyticsmodel.TopUser
		if err := rows.Scan(&item.UserID, &item.Count); err != nil {
			return nil, fmt.Errorf("scan top active user row: %w", err)
		}
		users = append(users, item)
	}
	return users, nil
}
