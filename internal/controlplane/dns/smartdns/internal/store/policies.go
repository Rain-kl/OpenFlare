// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store owns SmartDNS policy persistence.
package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

// Policy stores a SmartDNS traffic routing policy and its compiled JDM decision graph.
type Policy struct {
	ID                  uint      `json:"id" gorm:"primaryKey;autoIncrement"`
	Name                string    `json:"name" gorm:"size:128;not null"`
	Description         string    `json:"description" gorm:"size:255;not null;default:''"`
	ScopeType           string    `json:"scope_type" gorm:"size:16;not null;default:'all'"`
	ScopeDomainsJSON    string    `json:"scope_domains_json" gorm:"column:scope_domains_json;type:text;not null;default:'[]'"`
	StrategyType        string    `json:"strategy_type" gorm:"size:24;not null;default:'smart'"`
	Priority            int       `json:"priority" gorm:"not null;default:100;index:idx_of_dns_policies_priority"`
	TTL                 int       `json:"ttl" gorm:"not null;default:60"`
	MaxAnswers          int       `json:"max_answers" gorm:"not null;default:1"`
	Enabled             bool      `json:"enabled" gorm:"not null;default:true;index:idx_of_dns_policies_priority"`
	IsDefault           bool      `json:"is_default" gorm:"not null;default:false"`
	FallbackStrategy    string    `json:"fallback_strategy" gorm:"size:24;not null;default:'smart'"`
	FallbackNodeIDsJSON string    `json:"fallback_node_ids_json" gorm:"column:fallback_node_ids_json;type:text;not null;default:'[]'"`
	ConfigJSON          string    `json:"config_json" gorm:"column:config_json;type:text;not null;default:'{}'"`
	JDMJSON             string    `json:"jdm_json" gorm:"column:jdm_json;type:text;not null;default:'{}'"`
	Revision            int       `json:"revision" gorm:"not null;default:1"`
	CreatedAt           time.Time `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt           time.Time `json:"updated_at" gorm:"autoUpdateTime"`
}

// TableName returns the GORM table name.
func (Policy) TableName() string {
	return "of_dns_policies"
}

// ListPolicies lists SmartDNS routing policies in priority order.
func ListPolicies(ctx context.Context, enabledOnly bool) ([]Policy, error) {
	query := db.DB(ctx).Model(&Policy{})
	if enabledOnly {
		query = query.Where("enabled = ?", true)
	}
	var items []Policy
	err := query.Order("priority ASC, id ASC").Find(&items).Error
	return items, err
}

// CountEnabledPolicies counts currently active policies.
func CountEnabledPolicies(ctx context.Context) (int, error) {
	var count int64
	err := db.DB(ctx).Model(&Policy{}).Where("enabled = ?", true).Count(&count).Error
	return int(count), err
}

// PolicyName returns the display name of a referenced policy.
func PolicyName(ctx context.Context, id uint) (string, error) {
	var row Policy
	err := db.DB(ctx).Select("name").First(&row, id).Error
	return row.Name, err
}

// GetDNSPolicyByID returns a SmartDNS routing policy by primary key.
func GetDNSPolicyByID(ctx context.Context, id uint) (*Policy, error) {
	var item Policy
	if err := db.DB(ctx).First(&item, id).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// CreateDNSPolicy creates a new SmartDNS routing policy, clearing other defaults when IsDefault is true.
func CreateDNSPolicy(ctx context.Context, item *Policy) error {
	return db.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if item.IsDefault {
			if err := tx.Model(&Policy{}).Where("is_default = ?", true).Update("is_default", false).Error; err != nil {
				return err
			}
		}
		return tx.Create(item).Error
	})
}

// SaveDNSPolicy persists updates to a SmartDNS routing policy, maintaining single-default invariant.
func SaveDNSPolicy(ctx context.Context, item *Policy) error {
	return db.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if item.IsDefault {
			if err := tx.Model(&Policy{}).
				Where("id <> ? AND is_default = ?", item.ID, true).
				Update("is_default", false).Error; err != nil {
				return err
			}
		}
		return tx.Save(item).Error
	})
}

// SetDefaultDNSPolicy promotes the specified policy to the sole enabled default policy.
func SetDefaultDNSPolicy(ctx context.Context, id uint) error {
	return db.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var existing Policy
		if err := tx.First(&existing, id).Error; err != nil {
			return err
		}
		if err := tx.Model(&Policy{}).Where("is_default = ?", true).Update("is_default", false).Error; err != nil {
			return err
		}
		return tx.Model(&Policy{}).
			Where("id = ?", id).
			Updates(map[string]any{
				"is_default": true,
				"enabled":    true,
			}).Error
	})
}

// DeleteDNSPolicy removes a SmartDNS routing policy by ID.
func DeleteDNSPolicy(ctx context.Context, id uint) error {
	res := db.DB(ctx).Where("id = ?", id).Delete(&Policy{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
