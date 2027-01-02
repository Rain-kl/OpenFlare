// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"time"
)

const tableOfProxyRoutes = "of_proxy_routes"

// ProxyRoute OpenFlare 代理规则实体。
// 域名与证书仅通过 of_zone_domains 关联，不再持久化在本表。
type ProxyRoute struct { //nolint:dupl // Domain projection keeps JSON tags separate from GORM table model.
	ID                   uint         `json:"id"`
	SiteName             string       `json:"site_name"`
	OriginID             *uint        `json:"origin_id"`
	OriginURL            string       `json:"origin_url"`
	OriginHost           string       `json:"origin_host"`
	Upstreams            string       `json:"upstreams"`
	Enabled              bool         `json:"enabled"`
	EnableHTTPS          bool         `json:"enable_https"`
	EnableHTTP2          bool         `json:"enable_http2"`
	RedirectHTTP         bool         `json:"redirect_http"`
	LimitConnPerServer   int          `json:"limit_conn_per_server"`
	LimitConnPerIP       int          `json:"limit_conn_per_ip"`
	LimitRate            string       `json:"limit_rate"`
	LimitReqPerIP        string       `json:"limit_req_per_ip"`
	CacheEnabled         bool         `json:"cache_enabled"`
	CachePolicy          string       `json:"cache_policy"`
	CacheRules           string       `json:"cache_rules"`
	CacheShareScope      string       `json:"cache_share_scope"`
	CachePublicPaths     string       `json:"cache_public_paths"`
	CacheExcludePaths    string       `json:"cache_exclude_paths"`
	CachePurgeGeneration uint64       `json:"cache_purge_generation"`
	CacheAdvancedJSON    string       `json:"cache_advanced_json"`
	CustomHeaders        string       `json:"custom_headers"`
	BasicAuthEnabled     bool         `json:"basic_auth_enabled"`
	BasicAuthUsername    string       `json:"basic_auth_username"`
	BasicAuthPassword    string       `json:"basic_auth_password"`
	SiteAuthTTLHours     int          `json:"site_auth_ttl_hours"`
	SiteAuthKey          string       `json:"-"`
	SiteOIDCSourceID     uint64       `json:"-"`
	SiteOIDCIssuer       string       `json:"-"`
	SiteOIDCSubjects     string       `json:"-"`
	SiteOIDCEmails       string       `json:"-"`
	UpstreamType         string       `json:"upstream_type"`
	TunnelID             *uint        `json:"tunnel_id"`
	TunnelTargetAddr     string       `json:"tunnel_target_addr"`
	TunnelTargetProtocol string       `json:"tunnel_target_protocol"`
	TunnelOptionsJSON    string       `json:"tunnel_options_json"`
	PagesProjectID       *uint        `json:"pages_project_id"`
	ComputeRegionID      uint         `json:"compute_region_id"`
	ComputeProjectID     *uint        `json:"compute_project_id"`
	CreatedAt            time.Time    `json:"created_at"`
	UpdatedAt            time.Time    `json:"updated_at"`
	ZoneDomains          []ZoneDomain `json:"zone_domains,omitempty"`
}

type proxyRouteRow struct { //nolint:dupl // GORM persistence model intentionally mirrors ProxyRoute fields with DB tags.
	ID                   uint         `gorm:"primaryKey;autoIncrement"`
	SiteName             string       `gorm:"size:255;not null;default:''"`
	OriginID             *uint        `gorm:"index"`
	OriginURL            string       `gorm:"size:2048;not null"`
	OriginHost           string       `gorm:"size:255"`
	Upstreams            string       `gorm:"type:text;not null;default:'[]'"`
	Enabled              bool         `gorm:"not null;default:true"`
	EnableHTTPS          bool         `gorm:"column:enable_https;not null;default:false"`
	EnableHTTP2          bool         `gorm:"not null;default:true"`
	RedirectHTTP         bool         `gorm:"not null;default:false"`
	LimitConnPerServer   int          `gorm:"not null;default:0"`
	LimitConnPerIP       int          `gorm:"not null;default:0"`
	LimitRate            string       `gorm:"size:32;not null;default:''"`
	LimitReqPerIP        string       `gorm:"size:32;not null;default:''"`
	CacheEnabled         bool         `gorm:"not null;default:false"`
	CachePolicy          string       `gorm:"size:32;not null;default:''"`
	CacheRules           string       `gorm:"type:text;not null;default:'[]'"`
	CacheShareScope      string       `gorm:"size:32;not null;default:''"`
	CachePublicPaths     string       `gorm:"type:text;not null;default:'[]'"`
	CacheExcludePaths    string       `gorm:"type:text;not null;default:'[]'"`
	CachePurgeGeneration uint64       `gorm:"not null;default:0"`
	CacheAdvancedJSON    string       `gorm:"type:text;not null;default:'{}'"`
	CustomHeaders        string       `gorm:"type:text;not null;default:'[]'"`
	BasicAuthEnabled     bool         `gorm:"not null;default:false"`
	BasicAuthUsername    string       `gorm:"size:255;not null;default:''"`
	BasicAuthPassword    string       `gorm:"size:255;not null;default:''"`
	SiteAuthTTLHours     int          `gorm:"not null;default:0"`
	SiteAuthKey          string       `gorm:"size:64;not null;default:''"`
	SiteOIDCSourceID     uint64       `gorm:"column:site_oidc_source_id;index;not null;default:0"`
	SiteOIDCIssuer       string       `gorm:"column:site_oidc_issuer;type:text;not null;default:''"`
	SiteOIDCSubjects     string       `gorm:"column:site_oidc_subjects;type:text;not null;default:''"`
	SiteOIDCEmails       string       `gorm:"column:site_oidc_emails;type:text;not null;default:''"`
	UpstreamType         string       `gorm:"size:32;not null;default:'direct'"`
	TunnelID             *uint        `gorm:"index"`
	TunnelTargetAddr     string       `gorm:"size:512"`
	TunnelTargetProtocol string       `gorm:"size:16"`
	TunnelOptionsJSON    string       `gorm:"type:text;not null;default:'{}'"`
	PagesProjectID       *uint        `gorm:"index"`
	ComputeRegionID      uint         `gorm:"not null;default:0"`
	ComputeProjectID     *uint        `gorm:"index"`
	CreatedAt            time.Time    `gorm:"autoCreateTime"`
	UpdatedAt            time.Time    `gorm:"autoUpdateTime"`
	ZoneDomains          []ZoneDomain `gorm:"foreignKey:ProxyRouteID"`
}

// TableName 表名。
func (proxyRouteRow) TableName() string {
	return tableOfProxyRoutes
}
