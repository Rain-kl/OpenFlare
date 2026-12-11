// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logs

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"github.com/gorilla/websocket"
)

const (
	defaultLimit    = 200
	maxLimit        = 500
	defaultPage     = 1
	defaultPageSize = 20
	maxPageSize     = 100
	analyticsDays   = 7
	topActiveLimit  = 10
)

// logsResponse 历史日志查询响应
type logsResponse struct {
	Lines      []logger.LogEntry `json:"lines"`
	HasMore    bool              `json:"has_more"`
	NextCursor int               `json:"next_cursor"` // 用于加载更早日志的 cursor
}

// wsMessage WebSocket 消息格式
type wsMessage struct {
	Type string          `json:"type"` // "log" | "error"
	Data json.RawMessage `json:"data"`
}

// accessLogItem 访问日志单条数据
type accessLogItem struct {
	ID        uint64 `json:"id,string"`
	UserID    uint64 `json:"user_id,string"`
	Username  string `json:"username"`
	Nickname  string `json:"nickname"`
	Path      string `json:"path"`
	Method    string `json:"method"`
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent"`
	Headers   string `json:"headers"`
	Status    int32  `json:"status"`
	Latency   int64  `json:"latency"`
	CreatedAt string `json:"created_at"`
}

// accessLogsResponse 访问日志查询响应
type accessLogsResponse struct {
	Total uint64          `json:"total"`
	List  []accessLogItem `json:"list"`
}

// trendItem 趋势图数据点
type trendItem struct {
	Date  string `json:"date"`
	Count uint64 `json:"count"`
}

// browserItem 浏览器占比排行
type browserItem struct {
	Browser string `json:"browser"`
	Count   uint64 `json:"count"`
}

// topUserItem 活跃用户数据
type topUserItem struct {
	UserID   uint64 `json:"user_id,string"`
	Username string `json:"username"`
	Nickname string `json:"nickname"`
	Count    uint64 `json:"count"`
}

// logsAnalyticsResponse 访问日志数据分析结果
type logsAnalyticsResponse struct {
	Trend    []trendItem   `json:"trend"`
	Browsers []browserItem `json:"browsers"`
	TopUsers []topUserItem `json:"top_users"`
}

type accessLogsQuery struct {
	Page      int
	PageSize  int
	Username  string
	Path      string
	StartTime string
	EndTime   string
}

type userProfile struct {
	Username string
	Nickname string
}

func querySystemLogs(cursorStr, limitStr string) (logsResponse, error) {
	var cursor, limit int
	if err := parsePositiveInt(cursorStr, &cursor); err != nil {
		return logsResponse{}, newBadRequestError(errInvalidLogsCursor)
	}
	if err := parsePositiveInt(limitStr, &limit); err != nil || limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	if logger.GlobalRingBuffer == nil {
		return logsResponse{Lines: []logger.LogEntry{}}, nil
	}

	entries, hasMore := logger.GlobalRingBuffer.Query(cursor, limit)
	resp := logsResponse{
		Lines:   entries,
		HasMore: hasMore,
	}
	if len(entries) > 0 {
		resp.NextCursor = entries[0].Index
	}
	return resp, nil
}

func streamLogEntries(ctx context.Context, conn *websocket.Conn) {
	if logger.GlobalRingBuffer == nil {
		return
	}
	ch := logger.GlobalRingBuffer.Subscribe()
	defer logger.GlobalRingBuffer.Unsubscribe(ch)

	done := make(chan struct{})
	util.Go(func() {
		defer close(done)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	})

	for {
		select {
		case <-done:
			return
		case entry, ok := <-ch:
			if !ok {
				return
			}
			data, err := json.Marshal(entry)
			if err != nil {
				logger.WarnF(ctx, "[Logs] failed to marshal log entry for WebSocket: %v", err)
				continue
			}
			payload, err := json.Marshal(wsMessage{Type: "log", Data: data})
			if err != nil {
				logger.WarnF(ctx, "[Logs] failed to marshal WebSocket envelope: %v", err)
				continue
			}
			if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
				return
			}
		}
	}
}

func parsePageParams(pageRaw, pageSizeRaw string) (int, int) {
	page, _ := strconv.Atoi(pageRaw)
	if page < 1 {
		page = defaultPage
	}
	pageSize, _ := strconv.Atoi(pageSizeRaw)
	if pageSize < 1 {
		pageSize = defaultPageSize
	}
	if pageSize > maxPageSize {
		pageSize = maxPageSize
	}
	return page, pageSize
}

func buildAccessLogFilter(ctx context.Context, query accessLogsQuery) (analyticsmodel.AccessLogFilter, error) {
	filter := analyticsmodel.AccessLogFilter{
		Path: query.Path,
	}

	if query.Username != "" {
		userIDs, err := identity.ListUserIDsByUsernameContains(ctx, query.Username)
		if err != nil {
			return filter, newInternalError(errQueryAccessUsersFailed, err)
		}
		filter.UserIDs = userIDs
	}

	if query.StartTime != "" {
		t, err := parseAccessLogTime(query.StartTime)
		if err != nil {
			return filter, newBadRequestError(errInvalidTimeRange)
		}
		filter.StartTime = &t
	}

	if query.EndTime != "" {
		t, err := parseAccessLogTime(query.EndTime)
		if err != nil {
			return filter, newBadRequestError(errInvalidTimeRange)
		}
		filter.EndTime = &t
	}

	return filter, nil
}

func parseAccessLogTime(value string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02 15:04:05", value)
}

func loadUserProfiles(ctx context.Context, userIDs []uint64) map[uint64]userProfile {
	profiles := make(map[uint64]userProfile)
	if len(userIDs) == 0 {
		return profiles
	}

	uniqueIDs := make([]uint64, 0, len(userIDs))
	seen := make(map[uint64]struct{}, len(userIDs))
	for _, id := range userIDs {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return profiles
	}

	users, err := identity.ListUsersByIDs(ctx, uniqueIDs)
	if err != nil {
		logger.WarnF(ctx, "[Logs] failed to enrich access logs with user profiles: %v", err)
		return profiles
	}
	for _, u := range users {
		profiles[u.ID] = userProfile{
			Username: u.Username,
			Nickname: u.Nickname,
		}
	}
	return profiles
}

func enrichAccessLogsWithUsers(ctx context.Context, list []accessLogItem) {
	if len(list) == 0 {
		return
	}
	userIDs := make([]uint64, len(list))
	for i, item := range list {
		userIDs[i] = item.UserID
	}
	profiles := loadUserProfiles(ctx, userIDs)
	for i := range list {
		if profile, ok := profiles[list[i].UserID]; ok {
			list[i].Username = profile.Username
			list[i].Nickname = profile.Nickname
		}
	}
}

func queryAccessLogs(ctx context.Context, query accessLogsQuery) (accessLogsResponse, error) {
	store, err := logstore.Active(ctx)
	if err != nil {
		logger.ErrorF(ctx, "[Logs] Failed to get log storage instance: %v", err)
		return accessLogsResponse{}, newBadRequestError(errLogStorageDisabled)
	}

	filter, err := buildAccessLogFilter(ctx, query)
	if err != nil {
		return accessLogsResponse{}, err
	}
	if filter.UserIDs != nil && len(filter.UserIDs) == 0 {
		return accessLogsResponse{Total: 0, List: []accessLogItem{}}, nil
	}

	records, total, err := store.UserAccessLogs.List(ctx, filter, query.Page, query.PageSize)
	if err != nil {
		return accessLogsResponse{}, newInternalError(errQueryAccessLogsFailed, err)
	}
	if total == 0 {
		return accessLogsResponse{Total: 0, List: []accessLogItem{}}, nil
	}

	list := make([]accessLogItem, len(records))
	for i, logItem := range records {
		list[i] = accessLogItem{
			ID:        logItem.ID,
			UserID:    logItem.UserID,
			Path:      logItem.Path,
			Method:    logItem.Method,
			IP:        logItem.IP,
			UserAgent: logItem.UserAgent,
			Headers:   logItem.Headers,
			Status:    logItem.Status,
			Latency:   logItem.Latency,
			CreatedAt: logItem.CreatedAt.Format(time.RFC3339),
		}
	}
	enrichAccessLogsWithUsers(ctx, list)

	return accessLogsResponse{
		Total: total,
		List:  list,
	}, nil
}

func queryLogsAnalytics(ctx context.Context) (logsAnalyticsResponse, error) {
	store, err := logstore.Active(ctx)
	if err != nil {
		logger.ErrorF(ctx, "[Logs] Failed to get log storage instance: %v", err)
		return logsAnalyticsResponse{}, newBadRequestError(errAnalyticsDisabled)
	}

	year, month, day := time.Now().UTC().Date()
	startTime := time.Date(year, month, day-(analyticsDays-1), 0, 0, 0, 0, time.UTC)

	trendPoints, err := store.UserAccessLogs.GetDailyTrend(ctx, startTime, analyticsDays)
	if err != nil {
		return logsAnalyticsResponse{}, newInternalError(errQueryTrendsFailed, err)
	}
	trendList := make([]trendItem, len(trendPoints))
	for i, point := range trendPoints {
		trendList[i] = trendItem{
			Date:  point.Date,
			Count: point.Count,
		}
	}

	browserPoints, err := store.UserAccessLogs.GetBrowserDistribution(ctx, startTime)
	if err != nil {
		return logsAnalyticsResponse{}, newInternalError(errQueryBrowserDistFailed, err)
	}
	browserList := make([]browserItem, len(browserPoints))
	for i, point := range browserPoints {
		browserList[i] = browserItem{
			Browser: point.Browser,
			Count:   point.Count,
		}
	}

	topUserPoints, err := store.UserAccessLogs.GetTopActiveUsers(ctx, startTime, topActiveLimit)
	if err != nil {
		return logsAnalyticsResponse{}, newInternalError(errQueryTopUsersFailed, err)
	}

	topUsers := make([]topUserItem, len(topUserPoints))
	userIDs := make([]uint64, len(topUserPoints))
	for i, point := range topUserPoints {
		topUsers[i] = topUserItem{
			UserID: point.UserID,
			Count:  point.Count,
		}
		userIDs[i] = point.UserID
	}

	if profiles := loadUserProfiles(ctx, userIDs); len(profiles) > 0 {
		for i := range topUsers {
			if profile, ok := profiles[topUsers[i].UserID]; ok {
				topUsers[i].Username = profile.Username
				topUsers[i].Nickname = profile.Nickname
			}
		}
	}

	return logsAnalyticsResponse{
		Trend:    trendList,
		Browsers: browserList,
		TopUsers: topUsers,
	}, nil
}
