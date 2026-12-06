// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package db_manage provides router handlers for managing database tables,
// overview information, and executing custom SQL queries.
package db_manage

import (
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// GetDBOverview 获取数据库运行概览
// @Summary 获取数据库运行概览
// @Description 获取数据库类型、版本、名称、文件大小、表数量及当前连接数，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=db_manage.DBOverviewResponse} "获取成功"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/db-manage/overview [get]
func GetDBOverview(c *gin.Context) {
	overview, err := getDBOverview(c.Request.Context())
	if err != nil {
		abortDBManageError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(overview))
}

// ListDBTables 获取数据库所有表名
// @Summary 获取数据库所有表名
// @Description 返回当前数据库的所有用户自定义表名称列表，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=[]string} "获取成功"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/db-manage/tables [get]
func ListDBTables(c *gin.Context) {
	tables, err := listDBTables(c.Request.Context())
	if err != nil {
		abortDBManageError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(tables))
}

// GetDBTableData 分页获取指定数据表行数据
// @Summary 获取数据表内容
// @Description 分页查询指定数据表的列名、总数及截断展示后的行数据，需要管理员权限
// @Tags admin
// @Produce json
// @Security SessionCookie
// @Param table query string true "数据表名称"
// @Param page query int false "页码" default(1)
// @Param pageSize query int false "每页条数" default(10)
// @Success 200 {object} response.Any{data=db_manage.TableDataResponse} "获取成功"
// @Failure 400 {object} response.Any "参数或表名错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/db-manage/table-data [get]
func GetDBTableData(c *gin.Context) {
	var req GetTableDataRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return
	}
	data, err := getDBTableData(c.Request.Context(), req)
	if err != nil {
		abortDBManageError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(data))
}

// ExecuteSQL 执行 SQL 查询
// @Summary 执行 SQL 查询
// @Description 在当前数据库中执行任意自定义 SQL，如果是查询语句将返回格式化后的列与数据集，否则返回受影响行数，需要管理员权限
// @Tags admin
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param request body db_manage.ExecuteSQLRequest true "SQL 请求参数"
// @Success 200 {object} response.Any{data=db_manage.ExecuteSQLResponse} "执行完毕"
// @Failure 400 {object} response.Any "SQL 语句错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 403 {object} response.Any "无管理员权限"
// @Failure 500 {object} response.Any "内部错误"
// @Router /api/v1/admin/db-manage/query [post]
func ExecuteSQL(c *gin.Context) {
	var req ExecuteSQLRequest
	if !httpx.BindJSON(c, &req) {
		return
	}
	resp, err := executeSQL(c.Request.Context(), req.SQL)
	if err != nil {
		abortDBManageError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(resp))
}
