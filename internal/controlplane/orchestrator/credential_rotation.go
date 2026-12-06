// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package orchestrator

import (
	"context"
	"database/sql"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// RotateCredentials verifies stored credentials and optionally re-encrypts them in one transaction.
func RotateCredentials(ctx context.Context, oldSecret, newSecret string, apply bool) ([]db.CredentialRotationCount, error) {
	rewrap, err := credential.NewRewrapper(oldSecret, newSecret)
	if err != nil {
		return nil, err
	}
	prepare := []func(context.Context, string, func(string) (string, error)) (db.CredentialRotation, error){
		certificate.PrepareTLSKeyRotation,
		account.PrepareAuthorizationRotation,
		certificate.PrepareACMEKeyRotation,
		pointing.PrepareAuthorizationRotation,
	}
	counts := make([]db.CredentialRotationCount, 0, len(prepare))
	err = db.WithinTxOptions(ctx, &sql.TxOptions{ReadOnly: !apply}, func(txCtx context.Context) error {
		rotations := make([]db.CredentialRotation, 0, len(prepare))
		for _, field := range prepare {
			rotation, err := field(txCtx, credential.Prefix, rewrap)
			if err != nil {
				return err
			}
			counts = append(counts, rotation.Count)
			if apply {
				rotations = append(rotations, rotation)
			}
		}
		for _, rotation := range rotations {
			if err := rotation.Apply(txCtx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return counts, nil
}
