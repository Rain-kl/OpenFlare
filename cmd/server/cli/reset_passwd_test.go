// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedTestUser(t *testing.T, id uint64, username string) (*gorm.DB, identity.User) {
	t.Helper()
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	t.Cleanup(cleanup)

	u := identity.User{
		ID:          id,
		Username:    username,
		Nickname:    username,
		Email:       username + "@example.com",
		IsActive:    true,
		LastLoginAt: time.Now(),
	}
	require.NoError(t, u.SetEncryptedPassword("oldpassword"))
	require.NoError(t, identity.CreateUser(t.Context(), &u))
	return dbConn, u
}

func TestResetPasswdCmd_WithUserAndPassword(t *testing.T) {
	_, u := seedTestUser(t, 1001, "testuser1")

	token := identity.AccessToken{
		ID:          1,
		UserID:      u.ID,
		Name:        "testtoken",
		TokenHash:   "somehash",
		MaskedToken: "some...",
	}
	require.NoError(t, identity.CreateAccessToken(t.Context(), &token))

	cmd := newResetPasswdCommandWithMigrate(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--user", "testuser1", "--password", "newpassword123"})

	require.NoError(t, cmd.ExecuteContext(t.Context()))

	dbUser, err := identity.GetUserByID(t.Context(), u.ID)
	require.NoError(t, err)
	require.True(t, dbUser.CheckPassword("newpassword123"))
	require.False(t, dbUser.CheckPassword("oldpassword"))

	count, err := identity.CountAccessTokensByUserID(t.Context(), u.ID)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestResetPasswdCmd_WithUserAndRandomPassword(t *testing.T) {
	_, u := seedTestUser(t, 1002, "testuser2")

	cmd := newResetPasswdCommandWithMigrate(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--user", "testuser2"})

	require.NoError(t, cmd.ExecuteContext(t.Context()))

	dbUser, err := identity.GetUserByID(t.Context(), u.ID)
	require.NoError(t, err)
	require.False(t, dbUser.CheckPassword("oldpassword"))
}

func TestResetPasswdCmd_InteractiveMode(t *testing.T) {
	_, u := seedTestUser(t, 1003, "testuser3")

	cmd := newResetPasswdCommandWithMigrate(nil)
	var out bytes.Buffer
	cmd.SetIn(strings.NewReader("testuser3\n"))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(nil)

	require.NoError(t, cmd.ExecuteContext(t.Context()))

	dbUser, err := identity.GetUserByID(t.Context(), u.ID)
	require.NoError(t, err)
	require.False(t, dbUser.CheckPassword("oldpassword"))
}

func TestResetPasswdCmd_Errors(t *testing.T) {
	_, _ = seedTestUser(t, 1004, "existing-user")

	t.Run("empty interactive username", func(t *testing.T) {
		cmd := newResetPasswdCommandWithMigrate(nil)
		var out bytes.Buffer
		cmd.SetIn(strings.NewReader("   \n"))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.ExecuteContext(t.Context())
		require.Error(t, err)
	})

	t.Run("unknown username", func(t *testing.T) {
		cmd := newResetPasswdCommandWithMigrate(nil)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--user", "missing-user", "--password", "newpassword123"})
		err := cmd.ExecuteContext(t.Context())
		require.Error(t, err)
	})
}
