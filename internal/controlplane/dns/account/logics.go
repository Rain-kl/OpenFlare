// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package account discovers and routes verified DNS account scopes.
package account

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/openflare/dnsprovider"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// DNS account verification statuses.
const (
	StatusReady = store.StatusReady
	StatusError = store.StatusError
)

// Scope identifies a DNS zone visible to a provider credential.
type Scope = dnsprovider.Zone

const (
	scopeProbeTimeout     = 20 * time.Second
	errAccountUnavailable = "DNS account API is unavailable"
)

// ErrAmbiguousScope indicates several credentials have equally specific scopes.
var ErrAmbiguousScope = errors.New("multiple DNS accounts have the same matching zone")

// OpenAdapter loads the provider adapter for a known DNS account.
func OpenAdapter(ctx context.Context, id uint) (dnsprovider.Adapter, error) {
	row, err := store.GetDNSAccountByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return openAdapter(row)
}

func openAdapter(account *store.AccountRow) (dnsprovider.Adapter, error) {
	if account == nil {
		return nil, errors.New("DNS account was not found")
	}
	authorization, err := credential.Open(account.Authorization)
	if err != nil {
		return nil, err
	}
	return dnsprovider.New(account.Type, authorization)
}

// Refresh updates the API status and authorized zones for one DNS account.
func Refresh(ctx context.Context, id uint) (*View, error) {
	account, err := store.GetDNSAccountByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err = refresh(ctx, account); err != nil {
		return nil, err
	}
	return Get(ctx, id)
}

// ListDomains returns live zone names without changing saved account verification.
func ListDomains(ctx context.Context, id uint) ([]string, error) {
	account, err := store.GetDNSAccountByID(ctx, id)
	if err != nil {
		return nil, err
	}
	zones, err := listZones(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("list zones for DNS account %d (%s): %w", account.ID, account.Type, err)
	}
	names := make([]string, 0, len(zones))
	for _, zone := range zones {
		if zone.Name != "" {
			names = append(names, zone.Name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

func listZones(ctx context.Context, account *store.AccountRow) ([]dnsprovider.Zone, error) {
	probe, cancel := context.WithTimeout(ctx, scopeProbeTimeout)
	defer cancel()
	adapter, err := openAdapter(account)
	if err != nil {
		return nil, err
	}
	return adapter.ListZones(probe)
}

func refresh(ctx context.Context, account *store.AccountRow) error {
	started := time.Now().UTC()
	listed, err := listZones(ctx, account)
	scopes := make([]dnsprovider.Zone, 0)
	scopes = append(scopes, listed...)
	status := StatusReady
	if err != nil {
		status = StatusError
		logger.WarnF(ctx, "[DNS accounts] API verification failed: account_id=%d provider=%s error=%v", account.ID, account.Type, err)
	}
	sort.Slice(scopes, func(i, j int) bool { return scopes[i].Name < scopes[j].Name })
	if err = store.SaveDNSAccountVerification(ctx, account, started, status, scopes); err != nil {
		return err
	}
	account.VerificationStatus = status
	return nil
}

// Route contains the credential and zone selected for a DNS operation.
type Route struct {
	AccountID uint
	Provider  string
	Zone      dnsprovider.Zone
	account   *store.AccountRow
}

// Resolve matches the most specific zone. Existing record ownership and the
// migrated Cloudflare connection resolve equal-specificity matches.
func Resolve(ctx context.Context, name string, strictParent bool, preferred ...uint) (*Route, error) {
	accounts, err := store.ListDNSAccounts(ctx)
	if err != nil {
		return nil, err
	}
	return resolve(accounts, name, strictParent, preferred...)
}

func resolve(accounts []store.AccountRow, name string, strictParent bool, preferred ...uint) (*Route, error) {
	var matches []Route
	longest := 0
	for i := range accounts {
		account := &accounts[i]
		zone := dnsprovider.ZoneForName(account.Scopes, name, strictParent)
		if zone == nil || len(zone.Name) < longest {
			continue
		}
		if len(zone.Name) > longest {
			matches = matches[:0]
			longest = len(zone.Name)
		}
		matches = append(matches, Route{AccountID: account.ID, Provider: account.Type, Zone: *zone, account: account})
	}
	if len(matches) == 0 {
		return nil, nil
	}
	for _, id := range preferred {
		for _, route := range matches {
			if route.AccountID == id {
				return &route, nil
			}
		}
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("%w: %s", ErrAmbiguousScope, matches[0].Zone.Name)
	}
	return &matches[0], nil
}

// Open verifies that the selected scope passed its latest API check.
func (r *Route) Open() (dnsprovider.Adapter, error) {
	if r == nil || r.account == nil || r.account.VerificationStatus != StatusReady {
		return nil, errors.New(errAccountUnavailable)
	}
	return openAdapter(r.account)
}
