// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"

	dnsaccount "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	"github.com/Rain-kl/OpenFlare/internal/model"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

var clientFactory = func(token string) Client { return NewHTTPClient(token) }

// SetClientFactoryForTest replaces Cloudflare client construction for tests.
func SetClientFactoryForTest(factory func(string) Client) func() {
	previous := clientFactory
	clientFactory = factory
	return func() { clientFactory = previous }
}

// GetConnection returns the global connection state without its token.
func GetConnection(ctx context.Context) (*ConnectionView, error) {
	item, err := pointing.GetCFConnection(ctx)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &ConnectionView{}, nil
	}
	if err != nil {
		return nil, err
	}
	return connectionView(item), nil
}

// SaveConnection stores a DNS-account or standalone Cloudflare credential source.
func SaveConnection(ctx context.Context, input ConnectionInput) (*ConnectionView, error) {
	source := strings.TrimSpace(input.Source)
	item := &model.CFConnection{Source: source}
	switch source {
	case model.CFConnectionSourceDNSAccount:
		account, err := dnsaccount.Get(ctx, input.DNSAccountID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, newValidationError(errDNSAccountInvalid)
			}
			return nil, err
		}
		if !strings.EqualFold(strings.TrimSpace(account.Type), "cloudflare") {
			return nil, newValidationError(errDNSAccountInvalid)
		}
		item.DNSAccountID = &account.ID
	case model.CFConnectionSourceStandalone:
		token := strings.TrimSpace(input.APIToken)
		if token == "" {
			return nil, newValidationError(errStandaloneInputRequired)
		}
		payload, err := json.Marshal(map[string]string{"api_token": token})
		if err != nil {
			return nil, newValidationError(errStandaloneInputInvalid)
		}
		sealed, err := credential.Seal(string(payload))
		if err != nil {
			return nil, newValidationError(errStandaloneInputInvalid)
		}
		item.Authorization = sealed
	default:
		return nil, newValidationError(errConnectionSourceInvalid)
	}
	if err := pointing.UpsertCFConnection(ctx, item); err != nil {
		return nil, err
	}
	return connectionView(item), nil
}

// ClearConnection removes the configured Cloudflare credential.
func ClearConnection(ctx context.Context) error {
	return pointing.DeleteCFConnection(ctx)
}

// VerifyConnection verifies and marks the configured token ready.
func VerifyConnection(ctx context.Context) (*ConnectionView, error) {
	item, err := pointing.GetCFConnection(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newValidationError(errConnectionNotConfigured)
		}
		return nil, err
	}
	token, err := resolveToken(ctx, item)
	if err != nil {
		return nil, err
	}
	if err = clientFactory(token).VerifyToken(ctx); err != nil {
		item.Status = model.CFConnectionStatusError
		item.VerifiedAt = nil
		if persistErr := pointing.UpsertCFConnection(ctx, item); persistErr != nil {
			logger.ErrorF(ctx, "[Cloudflare] persist failed verification status failed: error=%v", persistErr)
		}
		return nil, newValidationError(errStandaloneInputInvalid)
	}
	now := time.Now()
	item.Status = model.CFConnectionStatusReady
	item.VerifiedAt = &now
	if err = pointing.UpsertCFConnection(ctx, item); err != nil {
		return nil, err
	}
	return connectionView(item), nil
}

func connectionView(item *model.CFConnection) *ConnectionView {
	return &ConnectionView{
		Configured: true,
		Ready:      item.Status == model.CFConnectionStatusReady,
		Source:     item.Source, DNSAccountID: item.DNSAccountID,
		Status: item.Status, VerifiedAt: item.VerifiedAt,
	}
}

func resolveToken(ctx context.Context, item *model.CFConnection) (string, error) {
	if item == nil {
		return "", newValidationError(errConnectionNotConfigured)
	}
	stored, err := resolveStoredAuthorization(ctx, item)
	if err != nil {
		return "", err
	}
	opened, err := credential.Open(stored)
	if err != nil {
		return "", newValidationError(errStandaloneInputInvalid)
	}
	var authorization map[string]string
	if err = json.Unmarshal([]byte(opened), &authorization); err != nil || strings.TrimSpace(authorization["api_token"]) == "" {
		return "", newValidationError(errStandaloneInputInvalid)
	}
	return strings.TrimSpace(authorization["api_token"]), nil
}

func resolveStoredAuthorization(ctx context.Context, item *model.CFConnection) (string, error) {
	switch item.Source {
	case model.CFConnectionSourceStandalone:
		return item.Authorization, nil
	case model.CFConnectionSourceDNSAccount:
		if item.DNSAccountID == nil {
			return "", newValidationError(errDNSAccountInvalid)
		}
		provider, cipher, err := dnsaccount.EncryptedCredential(ctx, *item.DNSAccountID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return "", newValidationError(errDNSAccountInvalid)
			}
			return "", err
		}
		if !strings.EqualFold(strings.TrimSpace(provider), "cloudflare") {
			return "", newValidationError(errDNSAccountInvalid)
		}
		return cipher, nil
	default:
		return "", newValidationError(errConnectionSourceInvalid)
	}
}
