// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package user

import (
	"context"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/stretchr/testify/require"
)

func TestLoginEmailCodeIsScopedAndConsumed(t *testing.T) {
	_, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ctx := context.Background()
	user := identity.User{ID: 224, Email: "codeduser@example.com"}
	other := identity.User{ID: 225, Email: user.Email}
	const code = "123456"

	require.NoError(t, db.SetJSON(ctx, getEmailCodeKey("login", loginEmailScope(&user)), code, emailCodeExpiry))
	require.EqualError(t, processLoginEmailVerification(ctx, code, &other), errEmailCodeInvalidOrExpired)
	require.NoError(t, processLoginEmailVerification(ctx, code, &user))
	require.EqualError(t, processLoginEmailVerification(ctx, code, &user), errEmailCodeInvalidOrExpired)
}

func TestLoginEmailAttemptLimitSurvivesNewChallenge(t *testing.T) {
	_, redisServer, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()
	ctx := context.Background()
	user := identity.User{ID: 224, Email: "codeduser@example.com"}

	for range maxLoginEmailAttempts {
		require.EqualError(t, processLoginEmailVerification(ctx, "111111", &user), errEmailCodeInvalidOrExpired)
	}
	key := getEmailCodeKey("login", loginEmailScope(&user))
	require.NoError(t, db.SetJSON(ctx, key, "222222", emailCodeExpiry))
	require.EqualError(t, processLoginEmailVerification(ctx, "222222", &user), errLoginRateLimited)
	redisServer.FastForward(emailCodeExpiry)
	require.NoError(t, db.SetJSON(ctx, key, "333333", emailCodeExpiry))
	require.NoError(t, processLoginEmailVerification(ctx, "333333", &user))
}
