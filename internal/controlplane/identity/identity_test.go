// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"context"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
)

func TestUserAndAccessTokenLifecycle(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := context.Background()

	user := &User{
		ID:       1001,
		Username: "alice",
		Nickname: "Alice",
		Email:    "alice@example.com",
		IsActive: true,
	}
	require.NoError(t, user.SetEncryptedPassword("S3cur3Pass!"))
	require.NoError(t, CreateUser(ctx, user))

	detail, err := GetAdminUserDetail(ctx, user.ID)
	require.NoError(t, err)
	require.Empty(t, detail.Password)

	full, err := GetUserByID(ctx, user.ID)
	require.NoError(t, err)
	require.True(t, full.CheckPassword("S3cur3Pass!"))

	rawToken, err := GenerateTokenString()
	require.NoError(t, err)
	hash1 := HashToken(rawToken)
	token := &AccessToken{
		ID:          2001,
		UserID:      user.ID,
		Name:        "cli",
		TokenHash:   hash1,
		MaskedToken: MaskTokenString(rawToken),
	}
	require.NoError(t, CreateAccessToken(ctx, token))

	loadedToken, err := GetAccessTokenByHash(ctx, hash1)
	require.NoError(t, err)
	require.Equal(t, user.ID, loadedToken.UserID)

	// CAS rotation must reject stale previousHash and succeed with current hash.
	token.TokenHash = HashToken("rotated-secret")
	require.Error(t, RotateAccessToken(ctx, token, "stale-hash"))
	require.NoError(t, RotateAccessToken(ctx, token, hash1))

	require.NoError(t, UpdateUserActive(ctx, user.ID, false))
	_, err = GetActiveUserByID(ctx, user.ID)
	require.Error(t, err)

	require.NoError(t, DeleteUserWithRelations(ctx, user.ID))
	count, err := CountAccessTokensByUserID(ctx, user.ID)
	require.NoError(t, err)
	require.Zero(t, count)
}
