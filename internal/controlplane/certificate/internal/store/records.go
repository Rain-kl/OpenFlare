// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import "time"

const (
	tableOfTLSCertificates = "of_tls_certificates"
	tableOfAcmeAccounts    = "of_acme_accounts"
)

// TLSCertificate OpenFlare TLS 证书实体。
type TLSCertificate struct {
	ID            uint      `json:"id"`
	Name          string    `json:"name"`
	CertPEM       string    `json:"-"`
	KeyPEM        string    `json:"-"`
	NotBefore     time.Time `json:"not_before"`
	NotAfter      time.Time `json:"not_after"`
	Remark        string    `json:"remark"`
	Provider      string    `json:"provider"`
	AcmeAccountID uint      `json:"acme_account_id"`
	DNSAccountID  uint      `json:"dns_account_id"`
	KeyAlgorithm  string    `json:"key_algorithm"`
	AutoRenew     bool      `json:"auto_renew"`
	PrimaryDomain string    `json:"primary_domain"`
	OtherDomains  string    `json:"other_domains"`
	DisableCNAME  bool      `json:"disable_cname"`
	SkipDNS       bool      `json:"skip_dns"`
	DNS1          string    `json:"dns1"`
	DNS2          string    `json:"dns2"`
	ApplyStatus   string    `json:"apply_status"`
	ApplyMessage  string    `json:"apply_message"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type tlsCertificateRow struct {
	ID            uint   `gorm:"primaryKey;autoIncrement"`
	Name          string `gorm:"uniqueIndex;size:255;not null"`
	CertPEM       string `gorm:"type:text;not null"`
	KeyPEM        string `gorm:"type:text;not null"`
	NotBefore     time.Time
	NotAfter      time.Time
	Remark        string `gorm:"size:255"`
	Provider      string `gorm:"size:64;default:upload"`
	AcmeAccountID uint
	DNSAccountID  uint
	KeyAlgorithm  string `gorm:"size:32"`
	AutoRenew     bool
	PrimaryDomain string `gorm:"size:255"`
	OtherDomains  string `gorm:"type:text"`
	DisableCNAME  bool
	SkipDNS       bool
	DNS1          string    `gorm:"size:128"`
	DNS2          string    `gorm:"size:128"`
	ApplyStatus   string    `gorm:"size:64;default:ready"`
	ApplyMessage  string    `gorm:"type:text"`
	CreatedAt     time.Time `gorm:"autoCreateTime"`
	UpdatedAt     time.Time `gorm:"autoUpdateTime"`
}

// TableName 表名。
func (tlsCertificateRow) TableName() string {
	return tableOfTLSCertificates
}

// AcmeAccount OpenFlare ACME 账号实体。
type AcmeAccount struct {
	ID         uint      `json:"id"`
	Email      string    `json:"email"`
	URL        string    `json:"url"`
	PrivateKey string    `json:"-"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type acmeAccountRow struct {
	ID         uint      `gorm:"primaryKey;autoIncrement"`
	Email      string    `gorm:"size:255"`
	URL        string    `gorm:"size:255"`
	PrivateKey string    `gorm:"type:text;not null"`
	CreatedAt  time.Time `gorm:"autoCreateTime"`
	UpdatedAt  time.Time `gorm:"autoUpdateTime"`
}

// TableName 表名。
func (acmeAccountRow) TableName() string {
	return tableOfAcmeAccounts
}
