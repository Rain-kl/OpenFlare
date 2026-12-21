// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db_manage

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"gorm.io/gorm"
)

const (
	maxStringLength = 200
	defaultPage     = 1
	defaultPageSize = 10
	maxPageSize     = 100
)

// DBOverviewResponse 数据库运行概览响应结构体
type DBOverviewResponse struct {
	Type        string `json:"type"`
	Version     string `json:"version"`
	Name        string `json:"name"`
	Size        string `json:"size"`
	TableCount  int64  `json:"table_count"`
	Connections int64  `json:"connections"`
}

// GetTableDataRequest 分页拉取表数据请求结构体
type GetTableDataRequest struct {
	Table    string `form:"table" binding:"required"`
	Page     int    `form:"page,default=1"`
	PageSize int    `form:"pageSize,default=10"`
}

// TableDataResponse 动态数据表响应结构体
type TableDataResponse struct {
	Columns []string         `json:"columns"`
	Total   int64            `json:"total"`
	Results []map[string]any `json:"results"`
}

// ExecuteSQLRequest 执行自定义 SQL 请求结构体
type ExecuteSQLRequest struct {
	SQL string `json:"sql" binding:"required"`
}

// ExecuteSQLResponse 执行自定义 SQL 响应结构体
type ExecuteSQLResponse struct {
	Type            string           `json:"type"` // "select" 或 "exec"
	Columns         []string         `json:"columns,omitempty"`
	Results         []map[string]any `json:"results,omitempty"`
	AffectedRows    int64            `json:"affected_rows"`
	ExecutionTimeMs int64            `json:"execution_time_ms"`
}

func requireDB(ctx context.Context) (*gorm.DB, error) {
	gormDB := db.DB(ctx)
	if gormDB == nil {
		return nil, newInternalError(errDatabaseUnavailable, nil)
	}
	return gormDB, nil
}

func getDBOverview(ctx context.Context) (DBOverviewResponse, error) {
	gormDB, err := requireDB(ctx)
	if err != nil {
		return DBOverviewResponse{}, err
	}
	if !config.Config.Database.Enabled {
		return getSQLiteOverview(gormDB), nil
	}
	return getPostgresOverview(gormDB), nil
}

// getSQLiteOverview 获取 SQLite 数据库概览信息
func getSQLiteOverview(gormDB *gorm.DB) DBOverviewResponse {
	name := db.SQLitePath()

	version := "SQLite"
	var ver string
	if err := gormDB.Raw("SELECT sqlite_version()").Scan(&ver).Error; err == nil && ver != "" {
		version = "SQLite " + ver
	}

	var tableCount int64
	if err := gormDB.Raw("SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'").Scan(&tableCount).Error; err != nil {
		tableCount = 0
	}

	return DBOverviewResponse{
		Type:        "sqlite",
		Version:     version,
		Name:        name,
		Size:        querySQLiteSize(gormDB, name),
		TableCount:  tableCount,
		Connections: openConnectionsCount(gormDB),
	}
}

func querySQLiteSize(_ *gorm.DB, name string) string {
	if fi, err := os.Stat(name); err == nil {
		size := max(fi.Size(), 0)
		return util.FormatBinaryBytes(uint64(size))
	}
	return "0 B"
}

// getPostgresOverview 获取 PostgreSQL 数据库概览信息
func getPostgresOverview(gormDB *gorm.DB) DBOverviewResponse {
	version := "PostgreSQL"
	var ver string
	if err := gormDB.Raw("SELECT version()").Scan(&ver).Error; err == nil && ver != "" {
		version = ver
	}

	sizeStr := "0 B"
	var sizeBytes sql.NullInt64
	if err := gormDB.Raw("SELECT pg_database_size(current_database())").Scan(&sizeBytes).Error; err == nil && sizeBytes.Valid {
		size := max(sizeBytes.Int64, 0)
		sizeStr = util.FormatBinaryBytes(uint64(size))
	}

	var tableCount int64
	if err := gormDB.Raw("SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema()").Scan(&tableCount).Error; err != nil {
		tableCount = 0
	}

	var connCount int64
	var pgc sql.NullInt64
	if err := gormDB.Raw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()").Scan(&pgc).Error; err == nil && pgc.Valid {
		connCount = pgc.Int64
	} else {
		connCount = openConnectionsCount(gormDB)
	}

	return DBOverviewResponse{
		Type:        "postgres",
		Version:     version,
		Name:        config.Config.Database.Database,
		Size:        sizeStr,
		TableCount:  tableCount,
		Connections: connCount,
	}
}

func openConnectionsCount(gormDB *gorm.DB) int64 {
	if sqlDB, err := gormDB.DB(); err == nil {
		return int64(sqlDB.Stats().OpenConnections)
	}
	return 1
}

func listDBTables(ctx context.Context) ([]string, error) {
	gormDB, err := requireDB(ctx)
	if err != nil {
		return nil, err
	}

	var tables []string
	if !config.Config.Database.Enabled {
		err = gormDB.Raw("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name").Scan(&tables).Error
	} else {
		err = gormDB.Raw("SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() ORDER BY table_name").Scan(&tables).Error
	}
	if err != nil {
		return nil, newInternalError(errListTablesFailed, err)
	}
	return tables, nil
}

func getDBTableData(ctx context.Context, req GetTableDataRequest) (TableDataResponse, error) {
	gormDB, err := requireDB(ctx)
	if err != nil {
		return TableDataResponse{}, err
	}

	tables, err := listDBTables(ctx)
	if err != nil {
		return TableDataResponse{}, err
	}
	var matchedTable string
	for _, tableName := range tables {
		if tableName == req.Table {
			matchedTable = tableName
			break
		}
	}
	if matchedTable == "" {
		return TableDataResponse{}, newBadRequestError(errTableNotFound)
	}

	quotedTable := `"` + strings.ReplaceAll(matchedTable, `"`, `""`) + `"`

	var total int64
	if err := gormDB.Raw("SELECT count(*) FROM " + quotedTable).Scan(&total).Error; err != nil {
		return TableDataResponse{}, newInternalError(errQueryRowsFailed, err)
	}

	page := max(req.Page, defaultPage)
	limit := req.PageSize
	if limit <= 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}
	offset := (page - 1) * limit

	rows, err := gormDB.Raw("SELECT * FROM "+quotedTable+" LIMIT ? OFFSET ?", limit, offset).Rows()
	if err != nil {
		return TableDataResponse{}, newInternalError(errQueryRowsFailed, err)
	}
	defer func() {
		_ = rows.Close()
	}()

	cols, results, err := scanDynamicRows(rows, maxStringLength)
	if err != nil {
		return TableDataResponse{}, newInternalError(errQueryRowsFailed, err)
	}

	return TableDataResponse{
		Columns: cols,
		Total:   total,
		Results: results,
	}, nil
}

func executeSQL(ctx context.Context, rawSQL string) (ExecuteSQLResponse, error) {
	gormDB, err := requireDB(ctx)
	if err != nil {
		return ExecuteSQLResponse{}, err
	}

	trimmedSQL := strings.TrimSpace(rawSQL)
	if trimmedSQL == "" {
		return ExecuteSQLResponse{}, newBadRequestError(errSQLEmpty)
	}

	startTime := time.Now()
	if isQuerySQL(trimmedSQL) {
		return executeSQLQuery(gormDB, trimmedSQL, startTime)
	}
	return executeSQLMutation(gormDB, trimmedSQL, startTime)
}

func isQuerySQL(trimmedSQL string) bool {
	lowerSQL := strings.ToLower(trimmedSQL)
	for _, kw := range []string{"select", "show", "explain", "describe", "pragma"} {
		if strings.HasPrefix(lowerSQL, kw) {
			return true
		}
	}
	return false
}

func executeSQLQuery(gormDB *gorm.DB, sqlStr string, startTime time.Time) (ExecuteSQLResponse, error) {
	rows, err := gormDB.Raw(sqlStr).Rows()
	if err != nil {
		return ExecuteSQLResponse{}, newBadRequestError(err.Error())
	}
	defer func() {
		_ = rows.Close()
	}()

	cols, results, err := scanDynamicRows(rows, 0)
	if err != nil {
		return ExecuteSQLResponse{}, newInternalError(errQueryRowsFailed, err)
	}

	return ExecuteSQLResponse{
		Type:            "select",
		Columns:         cols,
		Results:         results,
		AffectedRows:    int64(len(results)),
		ExecutionTimeMs: time.Since(startTime).Milliseconds(),
	}, nil
}

func executeSQLMutation(gormDB *gorm.DB, sqlStr string, startTime time.Time) (ExecuteSQLResponse, error) {
	tx := gormDB.Exec(sqlStr)
	if tx.Error != nil {
		return ExecuteSQLResponse{}, newBadRequestError(tx.Error.Error())
	}
	return ExecuteSQLResponse{
		Type:            "exec",
		AffectedRows:    tx.RowsAffected,
		ExecutionTimeMs: time.Since(startTime).Milliseconds(),
	}, nil
}

func scanDynamicRows(rows *sql.Rows, maxStringLen int) ([]string, []map[string]any, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}

	results := make([]map[string]any, 0)
	for rows.Next() {
		columns := make([]any, len(cols))
		columnPointers := make([]any, len(cols))
		for i := range columns {
			columnPointers[i] = &columns[i]
		}
		if err := rows.Scan(columnPointers...); err != nil {
			return nil, nil, err
		}

		rowMap := make(map[string]any, len(cols))
		for i, colName := range cols {
			rowMap[colName] = formatScannedValue(columns[i], maxStringLen)
		}
		results = append(results, rowMap)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return cols, results, nil
}

func formatScannedValue(val any, maxStringLen int) any {
	var strVal string
	switch typed := val.(type) {
	case []byte:
		strVal = string(typed)
	case string:
		strVal = typed
	default:
		return val
	}
	if maxStringLen > 0 {
		runes := []rune(strVal)
		if len(runes) > maxStringLen {
			return string(runes[:maxStringLen]) + "..."
		}
	}
	return strVal
}
