// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedTestUser(t *testing.T, id uint64, username string) (*gorm.DB, model.User) {
	t.Helper()
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	t.Cleanup(cleanup)

	u := model.User{
		ID:          id,
		Username:    username,
		Nickname:    username,
		Email:       username + "@example.com",
		IsActive:    true,
		LastLoginAt: time.Now(),
	}
	require.NoError(t, u.SetEncryptedPassword("oldpassword"))
	require.NoError(t, dbConn.Create(&u).Error)
	return dbConn, u
}

func TestResetPasswdCmd_WithUserAndPassword(t *testing.T) {
	dbConn, u := seedTestUser(t, 1001, "testuser1")

	token := model.AccessToken{
		ID:          1,
		UserID:      u.ID,
		Name:        "testtoken",
		TokenHash:   "somehash",
		MaskedToken: "some...",
	}
	require.NoError(t, dbConn.Create(&token).Error)

	cmd := newResetPasswdCommandWithMigrate(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--user", "testuser1", "--password", "newpassword123"})

	require.NoError(t, cmd.ExecuteContext(t.Context()))

	var dbUser model.User
	require.NoError(t, dbConn.Where("id = ?", u.ID).First(&dbUser).Error)
	require.True(t, dbUser.CheckPassword("newpassword123"))
	require.False(t, dbUser.CheckPassword("oldpassword"))

	var count int64
	require.NoError(t, dbConn.Model(&model.AccessToken{}).Where("user_id = ?", u.ID).Count(&count).Error)
	require.Zero(t, count)
}

func TestResetPasswdCmd_WithUserAndRandomPassword(t *testing.T) {
	dbConn, u := seedTestUser(t, 1002, "testuser2")

	cmd := newResetPasswdCommandWithMigrate(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--user", "testuser2"})

	require.NoError(t, cmd.ExecuteContext(t.Context()))

	var dbUser model.User
	require.NoError(t, dbConn.Where("id = ?", u.ID).First(&dbUser).Error)
	require.False(t, dbUser.CheckPassword("oldpassword"))
}

func TestResetPasswdCmd_InteractiveMode(t *testing.T) {
	dbConn, u := seedTestUser(t, 1003, "testuser3")

	cmd := newResetPasswdCommandWithMigrate(nil)
	var out bytes.Buffer
	cmd.SetIn(strings.NewReader("testuser3\n"))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(nil)

	require.NoError(t, cmd.ExecuteContext(t.Context()))

	var dbUser model.User
	require.NoError(t, dbConn.Where("id = ?", u.ID).First(&dbUser).Error)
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
