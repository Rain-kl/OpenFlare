// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"time"
)

const (
	tableOfZones       = "of_zones"
	tableOfZoneDomains = "of_zone_domains"
)

// Zone OpenFlare 注册根域实体。
type Zone struct {
	ID        uint      `json:"id"`
	Domain    string    `json:"domain"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type zoneRow struct {
	ID        uint      `gorm:"primaryKey;autoIncrement"`
	Domain    string    `gorm:"uniqueIndex:idx_of_zones_domain;size:255;not null"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
	UpdatedAt time.Time `gorm:"autoUpdateTime"`
}

// TableName 表名。
func (zoneRow) TableName() string {
	return tableOfZones
}

// ZoneDomain OpenFlare Zone 下的具体或通配符域名实体。
type ZoneDomain struct {
	ID           uint      `json:"id"`
	ZoneID       uint      `json:"zone_id"`
	ProxyRouteID *uint     `json:"proxy_route_id"`
	Domain       string    `json:"domain"`
	CertID       *uint     `json:"cert_id"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type zoneDomainRow struct {
	ID           uint      `gorm:"primaryKey;autoIncrement"`
	ZoneID       uint      `gorm:"not null;index:idx_of_zone_domains_zone_id"`
	ProxyRouteID *uint     `gorm:"index:idx_of_zone_domains_proxy_route_id"`
	Domain       string    `gorm:"uniqueIndex:idx_of_zone_domains_domain;size:255;not null"`
	CertID       *uint     `gorm:"index:idx_of_zone_domains_cert_id"`
	CreatedAt    time.Time `gorm:"autoCreateTime"`
	UpdatedAt    time.Time `gorm:"autoUpdateTime"`
}

// TableName 表名。
func (zoneDomainRow) TableName() string {
	return tableOfZoneDomains
}

// ZoneDomainCount 是每个 Zone 的登记域名记录数，通配符按一条记录计数。
type ZoneDomainCount struct {
	ZoneID uint  `json:"zone_id"`
	Count  int64 `json:"count"`
}
