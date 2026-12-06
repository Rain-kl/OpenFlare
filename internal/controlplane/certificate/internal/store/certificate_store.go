// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store isolates TLS certificate, ACME account, and cert delivery persistence inside internal/controlplane/certificate.
package store

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ListCertificates lists all TLS certificate rows ordered newest first.
func ListCertificates(ctx context.Context) ([]TLSCertificate, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var certificates []TLSCertificate
	if err := conn.Model(&tlsCertificateRow{}).Order("id desc").Find(&certificates).Error; err != nil {
		return nil, err
	}
	return certificates, nil
}

// GetCertificateByID loads one certificate by primary key.
func GetCertificateByID(ctx context.Context, id uint) (*TLSCertificate, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var certificate TLSCertificate
	if err := conn.Model(&tlsCertificateRow{}).First(&certificate, id).Error; err != nil {
		return nil, err
	}
	return &certificate, nil
}

// ListCertificatesByIDs batch-loads certificates by primary key.
func ListCertificatesByIDs(ctx context.Context, ids []uint) ([]TLSCertificate, error) {
	if len(ids) == 0 {
		return []TLSCertificate{}, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var certificates []TLSCertificate
	if err := conn.Model(&tlsCertificateRow{}).Where("id IN ?", ids).Find(&certificates).Error; err != nil {
		return nil, err
	}
	return certificates, nil
}

// CreateCertificate creates a TLS certificate row.
func CreateCertificate(ctx context.Context, certificate *TLSCertificate) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create((*tlsCertificateRow)(certificate)).Error
}

// SaveCertificate updates a TLS certificate row.
func SaveCertificate(ctx context.Context, certificate *TLSCertificate) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Save((*tlsCertificateRow)(certificate)).Error
}

// DeleteCertificate removes a TLS certificate row by ID.
func DeleteCertificate(ctx context.Context, id uint) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Delete(&tlsCertificateRow{}, id).Error
}

// CountCertificatesByDNSAccountID counts certificates referencing dnsAccountID.
func CountCertificatesByDNSAccountID(ctx context.Context, dnsAccountID uint) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	var count int64
	if err := conn.Model(&tlsCertificateRow{}).Where("dns_account_id = ?", dnsAccountID).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// GetAcmeAccountByID loads an ACME account by primary key.
func GetAcmeAccountByID(ctx context.Context, id uint) (*AcmeAccount, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var account AcmeAccount
	if err := conn.Model(&acmeAccountRow{}).First(&account, id).Error; err != nil {
		return nil, err
	}
	return &account, nil
}

// CreateAcmeAccount inserts a new ACME account row.
func CreateAcmeAccount(ctx context.Context, account *AcmeAccount) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Create((*acmeAccountRow)(account)).Error
}

// SaveAcmeAccount saves updates to an existing ACME account row.
func SaveAcmeAccount(ctx context.Context, account *AcmeAccount) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	return conn.Save((*acmeAccountRow)(account)).Error
}

// GetDefaultAcmeAccount returns the first ACME account, creating a default placeholder if empty.
func GetDefaultAcmeAccount(ctx context.Context) (*AcmeAccount, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var account AcmeAccount
	err := conn.Model(&acmeAccountRow{}).Order("id asc").First(&account).Error
	if err == nil {
		return &account, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	account = AcmeAccount{
		Email: "admin@openflare.dev",
	}
	if err = conn.Create((*acmeAccountRow)(&account)).Error; err != nil {
		return nil, err
	}
	return &account, nil
}

// UpsertNodeCertDeliveries persists memory-key delivery audit records for edge nodes.
func UpsertNodeCertDeliveries(ctx context.Context, deliveries []Delivery) error {
	if len(deliveries) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	rows := make([]deliveryRow, len(deliveries))
	for i, delivery := range deliveries {
		rows[i] = deliveryRow(delivery)
	}
	err := conn.Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "node_id"},
			{Name: "certificate_id"},
			{Name: "cert_sha256"},
		},
		DoUpdates: clause.Assignments(map[string]any{
			"release_sequence":  gorm.Expr("excluded.release_sequence"),
			"last_delivered_at": gorm.Expr("excluded.last_delivered_at"),
			"delivery_count":    gorm.Expr("of_node_cert_deliveries.delivery_count + 1"),
		}),
	}).Create(&rows).Error
	for i, row := range rows {
		deliveries[i] = Delivery(row)
	}
	return err
}

// ListNodeCertDeliveriesByNodeID returns certificate delivery audit rows for one node.
func ListNodeCertDeliveriesByNodeID(ctx context.Context, nodeID string) ([]Delivery, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var deliveries []Delivery
	if err := conn.Model(&deliveryRow{}).Where("node_id = ?", nodeID).Order("last_delivered_at desc, id desc").Find(&deliveries).Error; err != nil {
		return nil, err
	}
	return deliveries, nil
}

// ListNodeCertDeliveriesByCertificateID returns delivery audit rows for one certificate.
func ListNodeCertDeliveriesByCertificateID(ctx context.Context, certID uint) ([]Delivery, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var deliveries []Delivery
	if err := conn.Model(&deliveryRow{}).Where("certificate_id = ?", certID).Order("last_delivered_at desc, id desc").Find(&deliveries).Error; err != nil {
		return nil, err
	}
	return deliveries, nil
}
