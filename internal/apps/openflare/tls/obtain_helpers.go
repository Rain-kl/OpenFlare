// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tls

import (
	"context"
	"errors"
	"fmt"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tls/acme"
	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	"gorm.io/gorm"
)

func resolveAcmeAccount(ctx context.Context, cert *cpcert.TLSCertificate) (*cpcert.AcmeAccount, error) {
	if cert.AcmeAccountID != 0 {
		acmeAccount, err := cpcert.GetAcmeAccountByID(ctx, cert.AcmeAccountID)
		if err == nil {
			return acmeAccount, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("failed to get ACME account: %w", err)
		}
	}
	acmeAccount, err := cpcert.GetDefaultAcmeAccount(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get ACME account: %w", err)
	}
	cert.AcmeAccountID = acmeAccount.ID
	if err := cpcert.SaveCertificate(ctx, cert); err != nil {
		return nil, err
	}
	return acmeAccount, nil
}

func persistAcmeAccountUpdates(
	ctx context.Context,
	cert *cpcert.TLSCertificate,
	acmeAccount *cpcert.AcmeAccount,
	newAccountURL, newPrivateKeyPEM, acmePrivateKey string,
) error {
	accountChanged := (newPrivateKeyPEM != "" && acmePrivateKey != newPrivateKeyPEM) ||
		(newAccountURL != "" && acmeAccount.URL != newAccountURL)
	if !accountChanged {
		return nil
	}
	if newPrivateKeyPEM != "" && acmePrivateKey != newPrivateKeyPEM {
		sealedKey, sealErr := credential.Seal(newPrivateKeyPEM)
		if sealErr != nil {
			return fmt.Errorf("failed to seal ACME account key: %w", sealErr)
		}
		acmeAccount.PrivateKey = sealedKey
	}
	if newAccountURL != "" {
		acmeAccount.URL = newAccountURL
	}
	if acmeAccount.ID == 0 {
		if dbErr := cpcert.CreateAcmeAccount(ctx, acmeAccount); dbErr != nil {
			return fmt.Errorf("failed to create ACME account: %w", dbErr)
		}
	} else if dbErr := cpcert.SaveAcmeAccount(ctx, acmeAccount); dbErr != nil {
		return fmt.Errorf("failed to save ACME account: %w", dbErr)
	}
	cert.AcmeAccountID = acmeAccount.ID
	return cpcert.SaveCertificate(ctx, cert)
}

func saveObtainedCertificate(ctx context.Context, cert *cpcert.TLSCertificate, result *acme.CertificateResult) error {
	sealedKey, err := credential.Seal(result.KeyPEM)
	if err != nil {
		return fmt.Errorf("failed to seal certificate key: %w", err)
	}
	cert.CertPEM = result.CertPEM
	cert.KeyPEM = sealedKey
	cert.NotBefore = result.NotBefore
	cert.NotAfter = result.NotAfter
	cert.ApplyStatus = tlsApplyStatusReady
	cert.ApplyMessage = ""
	return cpcert.SaveCertificate(ctx, cert)
}
