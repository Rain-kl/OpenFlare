// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import "time"

// Delivery records when a TLS certificate's private key was delivered to an edge node's memory.
type Delivery struct {
	ID               uint      `json:"id"`
	NodeID           string    `json:"node_id"`
	CertificateID    uint      `json:"certificate_id"`
	CertSHA256       string    `json:"cert_sha256"`
	ReleaseSequence  int64     `json:"release_sequence"`
	DeliveryCount    int64     `json:"delivery_count"`
	FirstDeliveredAt time.Time `json:"first_delivered_at"`
	LastDeliveredAt  time.Time `json:"last_delivered_at"`
}

type deliveryRow struct {
	ID               uint      `gorm:"primaryKey;autoIncrement"`
	NodeID           string    `gorm:"size:64;not null;uniqueIndex:idx_of_node_cert_deliveries_unique;index:idx_of_node_cert_deliveries_node_id"`
	CertificateID    uint      `gorm:"not null;uniqueIndex:idx_of_node_cert_deliveries_unique;index:idx_of_node_cert_deliveries_cert_id"`
	CertSHA256       string    `gorm:"size:64;not null;default:'';uniqueIndex:idx_of_node_cert_deliveries_unique"`
	ReleaseSequence  int64     `gorm:"not null;default:0"`
	DeliveryCount    int64     `gorm:"not null;default:1"`
	FirstDeliveredAt time.Time `gorm:"not null"`
	LastDeliveredAt  time.Time `gorm:"not null"`
}

func (deliveryRow) TableName() string {
	return "of_node_cert_deliveries"
}
