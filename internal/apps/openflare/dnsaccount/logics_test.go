// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package dnsaccount

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/dnsprovider"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupDNSAccountTestDB(t *testing.T) {
	t.Helper()
	conn, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true})
	require.NoError(t, err)
	require.NoError(t, conn.AutoMigrate(&model.DNSAccount{}, &model.CFConnection{}))
	db.SetDB(conn)
	t.Cleanup(func() { db.SetDB(nil) })
}

func TestResolveLongestZoneAmbiguityAndPreferred(t *testing.T) {
	accounts := []model.DNSAccount{
		{
			ID:                 1,
			Type:               dnsprovider.Cloudflare,
			VerificationStatus: model.DNSAccountStatusReady,
			Scopes:             []model.DNSAccountScope{{ID: "z-root", Name: "example.com"}},
		},
		{
			ID:                 2,
			Type:               dnsprovider.Cloudflare,
			VerificationStatus: model.DNSAccountStatusReady,
			Scopes:             []model.DNSAccountScope{{ID: "z-sub-2", Name: "api.example.com"}},
		},
		{
			ID:                 3,
			Type:               dnsprovider.AliDNS,
			VerificationStatus: model.DNSAccountStatusReady,
			Scopes:             []model.DNSAccountScope{{ID: "z-sub-3", Name: "api.example.com"}},
		},
	}

	// Longest zone wins without ambiguity when unique at max length.
	route, err := Resolve(accounts[:2], "v1.api.example.com", false)
	require.NoError(t, err)
	require.NotNil(t, route)
	assert.Equal(t, uint(2), route.Account.ID)
	assert.Equal(t, "api.example.com", route.Zone.Name)

	// Equal-length conflict errors unless disambiguated by preferred account IDs.
	_, err = Resolve(accounts, "v1.api.example.com", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), errAmbiguousScope)

	route, err = Resolve(accounts, "v1.api.example.com", false, 3)
	require.NoError(t, err)
	require.NotNil(t, route)
	assert.Equal(t, uint(3), route.Account.ID)

	// strictParent skips exact apex equality and selects parent zone when available.
	route, err = Resolve(accounts[:2], "api.example.com", true)
	require.NoError(t, err)
	require.NotNil(t, route)
	assert.Equal(t, uint(1), route.Account.ID)

	unmatched, err := Resolve(accounts, "unrelated.org", false)
	require.NoError(t, err)
	assert.Nil(t, unmatched)
}

func TestOpenAdapterAndRouteNilAndUnreadyGuards(t *testing.T) {
	_, err := OpenAdapter(nil)
	require.Error(t, err)

	var nilRoute *Route
	_, err = nilRoute.Open()
	require.ErrorContains(t, err, errAccountUnavailable)

	_, err = (&Route{Account: &model.DNSAccount{VerificationStatus: model.DNSAccountStatusError}}).Open()
	require.ErrorContains(t, err, errAccountUnavailable)

	sealed, err := credential.Seal(`{"api_token":"valid-token"}`)
	require.NoError(t, err)
	adapter, err := (&Route{Account: &model.DNSAccount{
		Type:               dnsprovider.Cloudflare,
		Authorization:      sealed,
		VerificationStatus: model.DNSAccountStatusReady,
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
	account := &model.DNSAccount{
		Name:               "bad-cf",
		Type:               dnsprovider.Cloudflare,
		Authorization:      sealedInvalid,
		VerificationStatus: model.DNSAccountStatusReady,
		LastCheckedAt:      &now,
		Scopes:             []model.DNSAccountScope{{ID: "z1", Name: "example.com"}},
	}
	require.NoError(t, repository.CreateDNSAccountRecord(ctx, account))

	refreshed, err := Refresh(ctx, account.ID)
	require.NoError(t, err)
	assert.Equal(t, model.DNSAccountStatusError, refreshed.VerificationStatus)
	// Existing scopes stay intact on probe error so brief outages don't wipe cached zones.
	assert.Len(t, refreshed.Scopes, 1)

	_, err = Refresh(ctx, 99999)
	assert.True(t, errors.Is(err, gorm.ErrRecordNotFound))

	_, err = (&RefreshHandler{}).Execute(ctx, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "1 unavailable")
}
