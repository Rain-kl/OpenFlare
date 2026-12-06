// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package certificate owns TLS certificates, ACME accounts, and node private-key delivery audit records.
package certificate

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/certificate/internal/store"
)

// TLSCertificate describes a TLS certificate managed by the certificate module.
type TLSCertificate = store.TLSCertificate // @name model.TLSCertificate

// AcmeAccount describes an ACME account managed by the certificate module.
type AcmeAccount = store.AcmeAccount // @name model.AcmeAccount

// ListCertificates lists all persisted TLS certificates ordered newest first.
func ListCertificates(ctx context.Context) ([]TLSCertificate, error) {
	return store.ListCertificates(ctx)
}

// GetCertificateByID returns one certificate by primary key.
func GetCertificateByID(ctx context.Context, id uint) (*TLSCertificate, error) {
	return store.GetCertificateByID(ctx, id)
}

// ListCertificatesByIDs batch-loads certificates by primary key.
func ListCertificatesByIDs(ctx context.Context, ids []uint) ([]TLSCertificate, error) {
	return store.ListCertificatesByIDs(ctx, ids)
}

// CreateCertificate persists a new TLS certificate record.
func CreateCertificate(ctx context.Context, certificate *TLSCertificate) error {
	return store.CreateCertificate(ctx, certificate)
}

// SaveCertificate saves changes to an existing TLS certificate record.
func SaveCertificate(ctx context.Context, certificate *TLSCertificate) error {
	return store.SaveCertificate(ctx, certificate)
}

// DeleteCertificate deletes a TLS certificate record by primary key.
func DeleteCertificate(ctx context.Context, id uint) error {
	return store.DeleteCertificate(ctx, id)
}

// CountCertificatesByDNSAccountID counts certificates referencing dnsAccountID.
func CountCertificatesByDNSAccountID(ctx context.Context, dnsAccountID uint) (int64, error) {
	return store.CountCertificatesByDNSAccountID(ctx, dnsAccountID)
}

// GetAcmeAccountByID loads an ACME account by primary key.
func GetAcmeAccountByID(ctx context.Context, id uint) (*AcmeAccount, error) {
	return store.GetAcmeAccountByID(ctx, id)
}

// CreateAcmeAccount persists a new ACME account record.
func CreateAcmeAccount(ctx context.Context, account *AcmeAccount) error {
	return store.CreateAcmeAccount(ctx, account)
}

// SaveAcmeAccount saves updates to an existing ACME account record.
func SaveAcmeAccount(ctx context.Context, account *AcmeAccount) error {
	return store.SaveAcmeAccount(ctx, account)
}

// GetDefaultAcmeAccount returns the default ACME account, creating a placeholder if missing.
func GetDefaultAcmeAccount(ctx context.Context) (*AcmeAccount, error) {
	return store.GetDefaultAcmeAccount(ctx)
}

// Delivery describes a recorded private-key delivery to an edge node.
type Delivery = store.Delivery

// UpsertNodeCertDeliveries persists memory-key delivery audit records for edge nodes.
func UpsertNodeCertDeliveries(ctx context.Context, deliveries []Delivery) error {
	return store.UpsertNodeCertDeliveries(ctx, deliveries)
}

// ListNodeCertDeliveriesByNodeID returns all certificate delivery audit rows for one node.
func ListNodeCertDeliveriesByNodeID(ctx context.Context, nodeID string) ([]Delivery, error) {
	return store.ListNodeCertDeliveriesByNodeID(ctx, nodeID)
}

// ListNodeCertDeliveriesByCertificateID returns all node delivery audit rows for one certificate.
func ListNodeCertDeliveriesByCertificateID(ctx context.Context, certID uint) ([]Delivery, error) {
	return store.ListNodeCertDeliveriesByCertificateID(ctx, certID)
}
