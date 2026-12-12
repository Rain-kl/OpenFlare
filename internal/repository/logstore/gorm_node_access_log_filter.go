// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"fmt"
	"net"
	"strings"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm"
)

var gormNodeAccessLogFilterDialect = nodeAccessLogFilterDialect{
	// SQLite 和 PostgreSQL 通用计划无法从绑定参数推断非空，需显式匹配部分索引条件。
	requestIDExpr: "request_id <> '' AND request_id = ?",
	lowerHostExpr: "lower(trim(host))",
	likeOp:        `LIKE ? ESCAPE '\'`,
	inSliceArg:    true,
	emptyClause:   "",
}

// nodeAccessLogOrderClauseGORM 对齐 CH nodeAccessLogOrderClause：默认按 logged_at 排序；
// 仅支持 status_code/remote_addr/host/path 作为次排序列；其它 SortBy 直接报错（不静默忽略）。
func nodeAccessLogOrderClauseGORM(sortBy, sortOrder string) (string, error) {
	direction := normalizeSortDirection(sortOrder)
	switch strings.TrimSpace(sortBy) {
	case "", "logged_at":
		return "logged_at " + direction + ", id " + direction, nil
	case sortColumnStatusCode, sortColumnRemoteAddr, sortColumnHost, sortColumnPath:
		column := strings.TrimSpace(sortBy)
		return column + " " + direction + ", logged_at " + direction + ", id " + direction, nil
	default:
		return "", fmt.Errorf("unsupported sort_by: %s", sortBy)
	}
}

// applyNodeAccessLogPagination 镜像 CH ListNodeAccessLogs/IPSummariesNodeAccessLogs 的 0-based 分页：
// 仅 PageSize>0 时加 LIMIT PageSize OFFSET Page*PageSize（Page<0 归零）；PageSize<=0 时与 CH 一致
// 不加 LIMIT/OFFSET，返回全部匹配行。
func applyNodeAccessLogPagination(q *gorm.DB, f analyticsmodel.NodeAccessLogFilter) *gorm.DB {
	if f.PageSize <= 0 {
		return q
	}
	if f.Page < 0 {
		f.Page = 0
	}
	return q.Limit(f.PageSize).Offset(f.Page * f.PageSize)
}

func nodeAccessLogValueColumn(column string) (string, bool) {
	switch column {
	case "remote_addr", "host", "path", "region", "status_code", "user_agent", "cache_status":
		return column, true
	}
	return "", false
}

// buildNodeAccessLogFilterParts 拼装 GORM 节点访问日志过滤条件（无任何条件时返回空串与 nil）。
func buildNodeAccessLogFilterParts(db *gorm.DB, f analyticsmodel.NodeAccessLogFilter) (string, []any) {
	d := gormNodeAccessLogFilterDialect
	if f.RemoteAddrRange != nil {
		d.database = db.Name()
	}
	return buildNodeAccessLogFilterWithDialect(f, d)
}

// applyNodeAccessLogFilter 应用 GORM 节点访问日志过滤条件（与 CH 语义对齐）。
func applyNodeAccessLogFilter(q *gorm.DB, f analyticsmodel.NodeAccessLogFilter) *gorm.DB {
	if isPostgresDialect(q) {
		f.Since = ceilLogMicrosecond(f.Since)
		f.Until = ceilLogMicrosecond(f.Until)
	}
	cond, args := buildNodeAccessLogFilterParts(q, f)
	if cond == "" {
		return q
	}
	return q.Where(cond, args...)
}

// isIPLiteralHost 判断 host 是否为 IP 字面量，镜像旧 CH hostIsIP 判定：
// 含 ':' 且不以 '[' 开头 → 取首个 ':' 前片段；否则去除所有 '['/']' 后经 net.ParseIP 校验。
func isIPLiteralHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
		h, _, _ = strings.Cut(h, ":")
	} else {
		h = strings.NewReplacer("[", "", "]", "").Replace(h)
	}
	return net.ParseIP(strings.TrimSpace(h)) != nil
}
