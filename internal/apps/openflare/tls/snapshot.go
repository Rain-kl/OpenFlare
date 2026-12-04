// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tls

import (
	"context"
	"crypto/tls"
	"fmt"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"gorm.io/gorm"
)

// SnapshotCertificateFiles validates the requested site certificate key pairs and emits only certificates.
func SnapshotCertificateFiles(ctx context.Context, ids []uint) ([]edgeconfig.SupportFile, error) {
	rows, err := cpcert.ListCertificatesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[uint]model.TLSCertificate, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	files := make([]edgeconfig.SupportFile, 0, len(ids))
	for _, id := range ids {
		certificate, ok := byID[id]
		if !ok {
			return nil, gorm.ErrRecordNotFound
		}
		key, err := credential.Open(certificate.KeyPEM)
		if err != nil {
			return nil, fmt.Errorf("certificate %d private key: %w", id, err)
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, fmt.Errorf("certificate %d has no private key", id)
		}
		certPEM := strings.TrimSpace(certificate.CertPEM) + "\n"
		if _, err := tls.X509KeyPair([]byte(certPEM), []byte(key+"\n")); err != nil {
			return nil, fmt.Errorf("certificate %d key pair mismatch: %w", id, err)
		}
		files = append(files, edgeconfig.SupportFile{Path: fmt.Sprintf("%d.crt", id), Content: certPEM})
	}
	return files, nil
}
