// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tls

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"gorm.io/gorm"
)

// SnapshotCertificateFiles returns public PEM files and their validated leaves, never private keys.
func SnapshotCertificateFiles(ctx context.Context, ids []uint) ([]edgeconfig.SupportFile, map[uint]*x509.Certificate, error) {
	rows, err := cpcert.ListCertificatesByIDs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[uint]cpcert.TLSCertificate, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	files := make([]edgeconfig.SupportFile, 0, len(ids))
	leaves := make(map[uint]*x509.Certificate, len(ids))
	for _, id := range ids {
		certificate, ok := byID[id]
		if !ok {
			return nil, nil, gorm.ErrRecordNotFound
		}
		key, err := credential.Open(certificate.KeyPEM)
		if err != nil {
			return nil, nil, fmt.Errorf("certificate %d private key: %w", id, err)
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, nil, fmt.Errorf("certificate %d has no private key", id)
		}
		certPEM := strings.TrimSpace(certificate.CertPEM) + "\n"
		pair, err := tls.X509KeyPair([]byte(certPEM), []byte(key+"\n"))
		if err != nil {
			return nil, nil, fmt.Errorf("certificate %d key pair mismatch: %w", id, err)
		}
		leaves[id] = pair.Leaf
		files = append(files, edgeconfig.SupportFile{Path: fmt.Sprintf("%d.crt", id), Content: certPEM})
	}
	return files, leaves, nil
}
