// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"fmt"
	"strings"

	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

const (
	nodeAccessLogFilterClauseCapacity = 8

	nodeAccessLogColumnRemoteAddr = "remote_addr"
	nodeAccessLogColumnStatusCode = "status_code"
	nodeAccessLogColumnHost       = "host"
	nodeAccessLogColumnPath       = "path"
	nodeAccessLogColumnUserAgent  = "user_agent"
	nodeAccessLogColumnLoggedAt   = "logged_at"
)

var chNodeAccessLogFilterDialect = nodeAccessLogFilterDialect{
	database:      dbNameClickHouse,
	requestIDExpr: "request_id = ?",
	lowerHostExpr: "lowerUTF8(trim(host))",
	likeOp:        "LIKE ?",
	inSliceArg:    false,
	clickhouse:    true,
	emptyClause:   "1",
}

func buildCHNodeAccessLogFilterClause(filter analyticsmodel.NodeAccessLogFilter) (string, []any) {
	return buildNodeAccessLogFilterWithDialect(filter, chNodeAccessLogFilterDialect)
}

func combineCHNodeAccessLogSQLClauses(left, right string) string {
	if strings.TrimSpace(left) == "" || left == "TRUE" || left == "1" {
		return right
	}
	return left + " AND " + right
}

func chNodeAccessLogOrderClause(sortBy, sortOrder string) string {
	direction := normalizeSortDirection(sortOrder)
	column := nodeAccessLogColumnLoggedAt
	switch strings.TrimSpace(sortBy) {
	case nodeAccessLogColumnStatusCode, nodeAccessLogColumnRemoteAddr, nodeAccessLogColumnHost, nodeAccessLogColumnPath:
		column = strings.TrimSpace(sortBy)
	}
	if column == nodeAccessLogColumnLoggedAt {
		return column + " " + direction + ", id " + direction
	}
	return column + " " + direction + ", " + nodeAccessLogColumnLoggedAt + " " + direction + ", id " + direction
}

func chNodeAccessLogBucketEpochExpr(bucketSeconds int64) string {
	return fmt.Sprintf("toInt64(intDiv(toUnixTimestamp(logged_at), %d) * %d)", bucketSeconds, bucketSeconds)
}

func chNodeAccessLogEpochExpr() string {
	return "toInt64(toUnixTimestamp(logged_at))"
}

func chNodeAccessLogHostIsIPLiteralExpr() string {
	return `(
		toIPv4OrNull(trim(if(position(trim(host), ':') > 0 AND NOT startsWith(trim(host), '['), splitByChar(':', trim(host))[1], replaceRegexpAll(trim(host), '\\[|\\]', '')))) IS NOT NULL
		OR toIPv6OrNull(trim(if(position(trim(host), ':') > 0 AND NOT startsWith(trim(host), '['), splitByChar(':', trim(host))[1], replaceRegexpAll(trim(host), '\\[|\\]', '')))) IS NOT NULL
	)`
}

func chNodeAccessLogBucketOrderClause(sortBy, sortOrder string) string {
	direction := normalizeSortDirection(sortOrder)
	switch strings.TrimSpace(sortBy) {
	case "request_count":
		return "request_count " + direction + ", bucket_epoch DESC"
	default:
		return "bucket_epoch " + direction
	}
}

func chNodeAccessLogIPSummaryOrderClause(sortBy, sortOrder string) string {
	direction := normalizeSortDirection(sortOrder)
	column := "total_requests"
	switch strings.TrimSpace(sortBy) {
	case "request_length", "bytes_received":
		column = "request_length"
	case "bytes_sent":
		column = "bytes_sent"
	case "success_ratio":
		column = "success_ratio"
	case "last_seen_at":
		column = "last_seen_epoch"
	case "recent_requests":
		// Deprecated sort key; fall back to total_requests.
		column = "total_requests"
	case nodeAccessLogColumnRemoteAddr:
		column = nodeAccessLogColumnRemoteAddr
	}
	return column + " " + direction + ", last_seen_epoch DESC, remote_addr ASC"
}
