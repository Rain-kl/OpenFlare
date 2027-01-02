// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package fixtures

import (
	"time"
)

const tableOfProxyRoutes = "of_proxy_routes"

// ProxyRoute OpenFlare 代理规则实体。
// 域名与证书仅通过 of_zone_domains 关联，不再持久化在本表。
type ProxyRoute struct {
	ID                   uint         `json:"id" gorm:"primaryKey;autoIncrement"`
	SiteName             string       `json:"site_name" gorm:"size:255;not null;default:''"`
	OriginID             *uint        `json:"origin_id" gorm:"index"`
	OriginURL            string       `json:"origin_url" gorm:"size:2048;not null"`
	OriginHost           string       `json:"origin_host" gorm:"size:255"`
	Upstreams            string       `json:"upstreams" gorm:"type:text;not null;default:'[]'"`
	Enabled              bool         `json:"enabled" gorm:"not null;default:true"`
	EnableHTTPS          bool         `json:"enable_https" gorm:"column:enable_https;not null;default:false"`
	EnableHTTP2          bool         `json:"enable_http2" gorm:"not null;default:true"`
	RedirectHTTP         bool         `json:"redirect_http" gorm:"not null;default:false"`
	LimitConnPerServer   int          `json:"limit_conn_per_server" gorm:"not null;default:0"`
	LimitConnPerIP       int          `json:"limit_conn_per_ip" gorm:"not null;default:0"`
	LimitRate            string       `json:"limit_rate" gorm:"size:32;not null;default:''"`
	LimitReqPerIP        string       `json:"limit_req_per_ip" gorm:"size:32;not null;default:''"`
	CacheEnabled         bool         `json:"cache_enabled" gorm:"not null;default:false"`
	CachePolicy          string       `json:"cache_policy" gorm:"size:32;not null;default:''"`
	CacheRules           string       `json:"cache_rules" gorm:"type:text;not null;default:'[]'"`
	CacheShareScope      string       `json:"cache_share_scope" gorm:"size:32;not null;default:''"`
	CachePublicPaths     string       `json:"cache_public_paths" gorm:"type:text;not null;default:'[]'"`
	CacheExcludePaths    string       `json:"cache_exclude_paths" gorm:"type:text;not null;default:'[]'"`
	CachePurgeGeneration uint64       `json:"cache_purge_generation" gorm:"not null;default:0"`
	CacheAdvancedJSON    string       `json:"cache_advanced_json" gorm:"type:text;not null;default:'{}'"`
	CustomHeaders        string       `json:"custom_headers" gorm:"type:text;not null;default:'[]'"`
	BasicAuthEnabled     bool         `json:"basic_auth_enabled" gorm:"not null;default:false"`
	BasicAuthUsername    string       `json:"basic_auth_username" gorm:"size:255;not null;default:''"`
	BasicAuthPassword    string       `json:"basic_auth_password" gorm:"size:255;not null;default:''"`
	SiteAuthTTLHours     int          `json:"site_auth_ttl_hours" gorm:"not null;default:0"`
	SiteAuthKey          string       `json:"-" gorm:"size:64;not null;default:''"`
	SiteOIDCSourceID     uint64       `json:"-" gorm:"column:site_oidc_source_id;index;not null;default:0"`
	SiteOIDCIssuer       string       `json:"-" gorm:"column:site_oidc_issuer;type:text;not null;default:''"`
	SiteOIDCSubjects     string       `json:"-" gorm:"column:site_oidc_subjects;type:text;not null;default:''"`
	SiteOIDCEmails       string       `json:"-" gorm:"column:site_oidc_emails;type:text;not null;default:''"`
	UpstreamType         string       `json:"upstream_type" gorm:"size:32;not null;default:'direct'"`
	TunnelID             *uint        `json:"tunnel_id" gorm:"index"`
	TunnelTargetAddr     string       `json:"tunnel_target_addr" gorm:"size:512"`
	TunnelTargetProtocol string       `json:"tunnel_target_protocol" gorm:"size:16"`
	TunnelOptionsJSON    string       `json:"tunnel_options_json" gorm:"type:text;not null;default:'{}'"`
	PagesProjectID       *uint        `json:"pages_project_id" gorm:"index"`
	ComputeRegionID      uint         `json:"compute_region_id" gorm:"not null;default:0"`
	ComputeProjectID     *uint        `json:"compute_project_id" gorm:"index"`
	PerformancePolicyID  uint         `json:"-" gorm:"column:performance_policy_id;not null;default:0;index"`
	CreatedAt            time.Time    `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt            time.Time    `json:"updated_at" gorm:"autoUpdateTime"`
	ZoneDomains          []ZoneDomain `json:"zone_domains,omitempty" gorm:"foreignKey:ProxyRouteID"`
}

// TableName 表名。
func (ProxyRoute) TableName() string {
	return tableOfProxyRoutes
}
