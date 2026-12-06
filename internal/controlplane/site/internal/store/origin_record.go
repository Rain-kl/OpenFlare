// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"time"
)

// Origin OpenFlare 源站实体。
type Origin struct {
	ID        uint      `json:"id"`
	Name      string    `json:"name"`
	Address   string    `json:"address"`
	Remark    string    `json:"remark"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type originRow struct {
	ID        uint      `gorm:"primaryKey;autoIncrement"`
	Name      string    `gorm:"size:255;not null"`
	Address   string    `gorm:"uniqueIndex;size:255;not null"`
	Remark    string    `gorm:"size:255"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
	UpdatedAt time.Time `gorm:"autoUpdateTime"`
}

// TableName 表名。
func (originRow) TableName() string {
	return "of_origins"
}

// OriginRouteCount 源站关联的代理规则数量。
type OriginRouteCount struct {
	OriginID   uint  `json:"origin_id"`
	RouteCount int64 `json:"route_count"`
}

// OriginProxyRoute 源站模块查询代理规则时使用的最小字段集。
type OriginProxyRoute struct {
	ID        uint
	OriginID  *uint
	OriginURL string
	Upstreams string
	Enabled   bool
	UpdatedAt time.Time
}

type originProxyRouteRow struct {
	ID        uint      `gorm:"column:id;primaryKey"`
	OriginID  *uint     `gorm:"column:origin_id"`
	OriginURL string    `gorm:"column:origin_url"`
	Upstreams string    `gorm:"column:upstreams"`
	Enabled   bool      `gorm:"column:enabled"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

// TableName 表名。
func (originProxyRouteRow) TableName() string {
	return tableOfProxyRoutes
}
