// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package account

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/dnsprovider"
)

// Input carries the administrator's DNS provider account settings.
type Input struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	Authorization string `json:"authorization"`
}

// View is the account's public status and last verified scopes.
type View struct {
	ID                 uint               `json:"id"`
	Name               string             `json:"name"`
	Type               string             `json:"type"`
	Scopes             []dnsprovider.Zone `json:"scopes"`
	VerificationStatus string             `json:"verification_status"`
	LastCheckedAt      *time.Time         `json:"last_checked_at"`
	CreatedAt          time.Time          `json:"created_at"`
	UpdatedAt          time.Time          `json:"updated_at"`
}

// InvalidInput reports an invalid account name, provider change or credential.
type InvalidInput struct{ error }

func accountView(row *store.AccountRow) *View {
	return &View{
		ID: row.ID, Name: row.Name, Type: row.Type, Scopes: row.Scopes,
		VerificationStatus: row.VerificationStatus, LastCheckedAt: row.LastCheckedAt,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

// List returns the saved DNS accounts.
func List(ctx context.Context) ([]View, error) {
	rows, err := store.ListDNSAccounts(ctx)
	if err != nil || rows == nil {
		return nil, err
	}
	views := make([]View, len(rows))
	for i := range rows {
		views[i] = *accountView(&rows[i])
	}
	return views, nil
}

// Get returns the saved status for one account.
func Get(ctx context.Context, id uint) (*View, error) {
	row, err := store.GetDNSAccountByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return accountView(row), nil
}

// Create saves a validated provider credential and probes its DNS scopes.
func Create(ctx context.Context, input Input) (*View, error) {
	row := &store.AccountRow{Scopes: []dnsprovider.Zone{}}
	if err := applyInput(row, input); err != nil {
		return nil, err
	}
	if err := store.CreateDNSAccountRecord(ctx, row); err != nil {
		return nil, err
	}
	return Refresh(ctx, row.ID)
}

// Update replaces the credential and refreshes its verification state.
func Update(ctx context.Context, id uint, input Input) (*View, error) {
	row, err := store.GetDNSAccountByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if input.Type != row.Type {
		return nil, InvalidInput{errors.New("DNS account provider cannot be changed")}
	}
	if err = applyInput(row, input); err != nil {
		return nil, err
	}
	row.VerificationStatus = ""
	row.LastCheckedAt = nil
	if err = store.ReplaceDNSAccountCredential(ctx, row); err != nil {
		return nil, err
	}
	return Refresh(ctx, row.ID)
}

func applyInput(row *store.AccountRow, input Input) error {
	name, provider := strings.TrimSpace(input.Name), strings.ToLower(strings.TrimSpace(input.Type))
	authorization := strings.TrimSpace(input.Authorization)
	if name == "" {
		return InvalidInput{errors.New("DNS account name is required")}
	}
	if err := dnsprovider.ValidateCredentials(provider, authorization); err != nil {
		return InvalidInput{err}
	}
	sealed, err := credential.Seal(authorization)
	if err != nil {
		return err
	}
	row.Name, row.Type, row.Authorization = name, provider, sealed
	return nil
}

// Delete checks certificate and pointing references before removing the credential.
func Delete(ctx context.Context, id uint, checkReferences func(context.Context, uint) error) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if err := store.LockAccount(txCtx, id); err != nil {
			return err
		}
		if err := checkReferences(txCtx, id); err != nil {
			return err
		}
		return store.DeleteAccount(txCtx, id)
	})
}

// EncryptedCredential reads the credential for ACME and legacy Cloudflare provider adapters.
func EncryptedCredential(ctx context.Context, id uint) (provider, authorization string, err error) {
	row, err := store.GetDNSAccountByID(ctx, id)
	if err != nil {
		return "", "", err
	}
	return row.Type, row.Authorization, nil
}
