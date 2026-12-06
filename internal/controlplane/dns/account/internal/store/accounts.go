// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store owns DNS account persistence.
package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/dnsprovider"
	"gorm.io/gorm/clause"
)

// DNS account verification statuses.
const (
	StatusReady = "ready"
	StatusError = "error"
)

// AccountRow OpenFlare DNS 账号实体。
type AccountRow struct {
	ID                 uint               `json:"id" gorm:"primaryKey;autoIncrement"`
	Name               string             `json:"name" gorm:"size:255;not null"`
	Type               string             `json:"type" gorm:"size:64;not null"`
	Authorization      string             `json:"-" gorm:"type:text;not null"`
	Scopes             []dnsprovider.Zone `json:"scopes" gorm:"serializer:json;type:text;not null;default:'[]'"`
	VerificationStatus string             `json:"verification_status" gorm:"size:16;not null;default:''"`
	LastCheckedAt      *time.Time         `json:"last_checked_at"`
	CreatedAt          time.Time          `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt          time.Time          `json:"updated_at" gorm:"autoUpdateTime"`
}

// TableName 表名。
func (AccountRow) TableName() string {
	return "of_dns_accounts"
}

// ListDNSAccounts 列出全部 DNS 账号（授权信息不通过 JSON 暴露）。
func ListDNSAccounts(ctx context.Context) ([]AccountRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var accounts []AccountRow
	if err := conn.Order("id desc").Find(&accounts).Error; err != nil {
		return nil, err
	}
	return accounts, nil
}

// GetDNSAccountByID 按 ID 查询 DNS 账号。
func GetDNSAccountByID(ctx context.Context, id uint) (*AccountRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var account AccountRow
	if err := conn.First(&account, id).Error; err != nil {
		return nil, err
	}
	return &account, nil
}

// CreateDNSAccountRecord 创建 DNS 账号。
func CreateDNSAccountRecord(ctx context.Context, account *AccountRow) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create(account).Error
}

// DeleteAccount removes the credential after references have been checked.
func DeleteAccount(ctx context.Context, id uint) error {
	return db.DB(ctx).Delete(&AccountRow{}, id).Error
}

// SaveDNSAccountVerification publishes the latest probe for the same credentials.
func SaveDNSAccountVerification(ctx context.Context, account *AccountRow, started time.Time, status string, scopes []dnsprovider.Zone) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	result := conn.Model(account).
		Where(`"authorization" = ? AND type = ?`, account.Authorization, account.Type).
		Where("last_checked_at IS NULL OR last_checked_at <= ?", started).
		Select("verification_status", "last_checked_at")
	update := AccountRow{VerificationStatus: status, LastCheckedAt: &started}
	if status == StatusReady {
		update.Scopes = scopes
		result = result.Select("verification_status", "last_checked_at", "scopes")
	}
	return result.Updates(&update).Error
}

// ReplaceDNSAccountCredential updates a saved credential without recreating deleted rows.
func ReplaceDNSAccountCredential(ctx context.Context, account *AccountRow) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Model(account).Select("name", "type", "authorization", "scopes", "verification_status", "last_checked_at").Updates(account).Error
}

// LockAccount serializes credential removal for an existing account.
func LockAccount(ctx context.Context, id uint) error {
	var row AccountRow
	return db.DB(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&row, id).Error
}
