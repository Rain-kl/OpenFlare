// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package account

import (
	"context"
	"errors"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/dnsprovider"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupDNSAccountTestDB(t *testing.T) {
	t.Helper()
	conn, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true})
	require.NoError(t, err)
	require.NoError(t, conn.AutoMigrate(&store.AccountRow{}, &model.CFConnection{}))
	db.SetDB(conn)
	t.Cleanup(func() { db.SetDB(nil) })
}

func TestResolveLongestZoneAmbiguityAndPreferred(t *testing.T) {
	accounts := []store.AccountRow{
		{
			ID:                 1,
			Type:               dnsprovider.Cloudflare,
			VerificationStatus: fixtures.DNSAccountStatusReady,
			Scopes:             []fixtures.DNSAccountScope{{ID: "z-root", Name: "example.com"}},
		},
		{
			ID:                 2,
			Type:               dnsprovider.Cloudflare,
			VerificationStatus: fixtures.DNSAccountStatusReady,
			Scopes:             []fixtures.DNSAccountScope{{ID: "z-sub-2", Name: "api.example.com"}},
		},
		{
			ID:                 3,
			Type:               dnsprovider.AliDNS,
			VerificationStatus: fixtures.DNSAccountStatusReady,
			Scopes:             []fixtures.DNSAccountScope{{ID: "z-sub-3", Name: "api.example.com"}},
		},
	}

	// Longest zone wins without ambiguity when unique at max length.
	route, err := resolve(accounts[:2], "v1.api.example.com", false)
	require.NoError(t, err)
	require.NotNil(t, route)
	assert.Equal(t, uint(2), route.AccountID)
	assert.Equal(t, "api.example.com", route.Zone.Name)

	// Equal-length conflict errors unless disambiguated by preferred account IDs.
	_, err = resolve(accounts, "v1.api.example.com", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), ErrAmbiguousScope.Error())

	route, err = resolve(accounts, "v1.api.example.com", false, 3)
	require.NoError(t, err)
	require.NotNil(t, route)
	assert.Equal(t, uint(3), route.AccountID)

	// strictParent skips exact apex equality and selects parent zone when available.
	route, err = resolve(accounts[:2], "api.example.com", true)
	require.NoError(t, err)
	require.NotNil(t, route)
	assert.Equal(t, uint(1), route.AccountID)

	unmatched, err := resolve(accounts, "unrelated.org", false)
	require.NoError(t, err)
	assert.Nil(t, unmatched)
}

func TestOpenAdapterAndRouteNilAndUnreadyGuards(t *testing.T) {
	_, err := openAdapter(nil)
	require.Error(t, err)

	var nilRoute *Route
	_, err = nilRoute.Open()
	require.ErrorContains(t, err, errAccountUnavailable)

	_, err = (&Route{account: &store.AccountRow{VerificationStatus: fixtures.DNSAccountStatusError}}).Open()
	require.ErrorContains(t, err, errAccountUnavailable)

	sealed, err := credential.Seal(`{"api_token":"valid-token"}`)
	require.NoError(t, err)
	adapter, err := (&Route{account: &store.AccountRow{
		Type:               dnsprovider.Cloudflare,
		Authorization:      sealed,
		VerificationStatus: fixtures.DNSAccountStatusReady,
	}}).Open()
	require.NoError(t, err)
	assert.NotNil(t, adapter)
}

func TestRefreshAndRefreshTaskExecution(t *testing.T) {
	setupDNSAccountTestDB(t)
	ctx := context.Background()

	sealedInvalid, err := credential.Seal(`{"api_token":""}`)
	require.NoError(t, err)
	now := time.Now().UTC().Add(-time.Minute)
	account := &store.AccountRow{
		Name:               "bad-cf",
		Type:               dnsprovider.Cloudflare,
		Authorization:      sealedInvalid,
		VerificationStatus: fixtures.DNSAccountStatusReady,
		LastCheckedAt:      &now,
		Scopes:             []fixtures.DNSAccountScope{{ID: "z1", Name: "example.com"}},
	}
	require.NoError(t, store.CreateDNSAccountRecord(ctx, account))

	refreshed, err := Refresh(ctx, account.ID)
	require.NoError(t, err)
	assert.Equal(t, fixtures.DNSAccountStatusError, refreshed.VerificationStatus)
	// Existing scopes stay intact on probe error so brief outages don't wipe cached zones.
	assert.Len(t, refreshed.Scopes, 1)

	_, err = Refresh(ctx, 99999)
	assert.True(t, errors.Is(err, gorm.ErrRecordNotFound))

	_, err = (&RefreshHandler{}).Execute(ctx, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "1 unavailable")
}

func TestStaleVerificationDoesNotReplaceSavedScopes(t *testing.T) {
	setupDNSAccountTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC()
	scopes := []fixtures.DNSAccountScope{{ID: "zone-1", Name: "example.com"}}
	row := store.AccountRow{
		Name: "scope verification", Type: dnsprovider.Cloudflare, Authorization: "fixture",
		VerificationStatus: fixtures.DNSAccountStatusReady, LastCheckedAt: &now, Scopes: scopes,
	}
	require.NoError(t, store.CreateDNSAccountRecord(ctx, &row))
	require.NoError(t, store.SaveDNSAccountVerification(ctx, &row, now.Add(time.Second), fixtures.DNSAccountStatusError, nil))
	require.NoError(t, store.SaveDNSAccountVerification(ctx, &row, now, fixtures.DNSAccountStatusReady, nil))
	current, err := Get(ctx, row.ID)
	require.NoError(t, err)
	require.Equal(t, scopes, current.Scopes)
	require.Equal(t, fixtures.DNSAccountStatusError, current.VerificationStatus)
}
