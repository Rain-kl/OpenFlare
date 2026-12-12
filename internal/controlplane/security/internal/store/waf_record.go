// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"errors"
	"time"
)

// WAFRuleGroup stores a WAF rule group.
type WAFRuleGroup struct {
	ID        uint      `json:"id"`
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	IsGlobal  bool      `json:"is_global"`
	Graph     string    `json:"graph"`
	Revision  uint64    `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type wafRuleGroupRow struct {
	ID        uint      `gorm:"primaryKey;autoIncrement"`
	Name      string    `gorm:"size:255;not null"`
	Enabled   bool      `gorm:"not null;default:true"`
	IsGlobal  bool      `gorm:"not null;default:false;index"`
	Graph     string    `gorm:"type:text;not null;default:''"`
	Revision  uint64    `gorm:"not null;default:1"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
	UpdatedAt time.Time `gorm:"autoUpdateTime"`
}

func (wafRuleGroupRow) TableName() string {
	return "of_waf_rule_groups"
}

// WAFIPGroup stores a WAF IP group.
type WAFIPGroup struct {
	BuiltinKey              string     `json:"builtin_key,omitempty"`
	ID                      uint       `json:"id"`
	Name                    string     `json:"name"`
	Type                    string     `json:"type"`
	Enabled                 bool       `json:"enabled"`
	IPList                  string     `json:"ip_list"`
	AutoConfig              string     `json:"auto_config"`
	ExtIPs                  string     `json:"ext_ips"`
	SubscriptionURL         string     `json:"subscription_url"`
	SubscriptionFormat      string     `json:"subscription_format"`
	SubscriptionMappingRule string     `json:"subscription_mapping_rule"`
	SyncIntervalMinutes     int        `json:"sync_interval_minutes"`
	LastSyncedAt            *time.Time `json:"last_synced_at"`
	NextSyncAt              *time.Time `json:"next_sync_at"`
	LastSyncStatus          string     `json:"last_sync_status"`
	LastSyncMessage         string     `json:"last_sync_message"`
	CreatedAt               time.Time  `json:"created_at"`
	UpdatedAt               time.Time  `json:"updated_at"`
}

type wafIPGroupRow struct {
	BuiltinKey              string `gorm:"not null;default:''"`
	ID                      uint   `gorm:"primaryKey;autoIncrement"`
	Name                    string `gorm:"size:255;not null"`
	Type                    string `gorm:"size:32;not null;index"`
	Enabled                 bool   `gorm:"not null"`
	IPList                  string `gorm:"type:text;not null;default:'[]'"`
	AutoConfig              string `gorm:"type:text;not null;default:'{}'"`
	ExtIPs                  string `gorm:"type:text;not null;default:'[]'"`
	SubscriptionURL         string `gorm:"size:2048;not null;default:''"`
	SubscriptionFormat      string `gorm:"size:32;not null;default:'text'"`
	SubscriptionMappingRule string `gorm:"size:255;not null;default:''"`
	SyncIntervalMinutes     int    `gorm:"not null;default:1440"`
	LastSyncedAt            *time.Time
	NextSyncAt              *time.Time `gorm:"index"`
	LastSyncStatus          string     `gorm:"size:32;not null;default:''"`
	LastSyncMessage         string     `gorm:"type:text;not null;default:''"`
	CreatedAt               time.Time  `gorm:"autoCreateTime"`
	UpdatedAt               time.Time  `gorm:"autoUpdateTime"`
}

func (wafIPGroupRow) TableName() string {
	return "of_waf_ip_groups"
}

// WAFRuleGroupBinding binds a rule group to a proxy route.
type WAFRuleGroupBinding struct {
	ID           uint      `json:"id"`
	RuleGroupID  uint      `json:"rule_group_id"`
	ProxyRouteID uint      `json:"proxy_route_id"`
	Sequence     int       `json:"sequence"`
	CreatedAt    time.Time `json:"created_at"`
}

type wafBindingRow struct {
	ID           uint      `gorm:"primaryKey;autoIncrement"`
	RuleGroupID  uint      `gorm:"not null;uniqueIndex:idx_of_waf_group_route"`
	ProxyRouteID uint      `gorm:"not null;uniqueIndex:idx_of_waf_group_route;index"`
	Sequence     int       `gorm:"not null;default:0"`
	CreatedAt    time.Time `gorm:"autoCreateTime"`
}

// ErrWAFRuleRevisionConflict indicates that a rule graph was updated from a stale revision.
var ErrWAFRuleRevisionConflict = errors.New("waf rule revision conflict")

func (wafBindingRow) TableName() string {
	return "of_waf_rule_group_bindings"
}
