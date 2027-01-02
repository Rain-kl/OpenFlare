// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package identity owns local accounts and their authentication records.
package identity

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity/internal/store"
)

// SingleActiveAdminID returns the sole active non-system administrator ID when unambiguous.
func SingleActiveAdminID(ctx context.Context) (uint64, error) {
	return store.SingleActiveAdminID(ctx)
}

// ListActiveAdminIDs returns the IDs of all active non-system administrators ordered by ID ascending.
func ListActiveAdminIDs(ctx context.Context) ([]uint64, error) {
	return store.ListActiveAdminIDs(ctx)
}

// AdminUserListFilter scopes the admin account query.
type AdminUserListFilter = store.AdminUserListFilter

// UserAdminFlags contains the fields used by admin authorization.
type UserAdminFlags = store.UserAdminFlags

// GetUserByID loads a user by ID.
func GetUserByID(ctx context.Context, id uint64) (User, error) {
	return store.GetUserByID(ctx, id)
}

// GetUserByUsername loads a user by username.
func GetUserByUsername(ctx context.Context, username string) (User, error) {
	return store.GetUserByUsername(ctx, username)
}

// GetSystemUser loads the built-in system user, or returns a synthetic fallback.
func GetSystemUser(ctx context.Context) User {
	return store.GetSystemUser(ctx)
}

// GetFirstAdminUser loads the earliest admin user.
func GetFirstAdminUser(ctx context.Context) (User, error) {
	return store.GetFirstAdminUser(ctx)
}

// ListAdminUsers returns paginated users for the admin console.
func ListAdminUsers(ctx context.Context, filter AdminUserListFilter) (int64, []User, error) {
	return store.ListAdminUsers(ctx, filter)
}

// GetAdminUserDetail loads full user profile fields for admin detail view.
func GetAdminUserDetail(ctx context.Context, id uint64) (User, error) {
	return store.GetAdminUserDetail(ctx, id)
}

// GetUserAdminFlags loads id and is_admin for authorization checks.
func GetUserAdminFlags(ctx context.Context, id uint64) (UserAdminFlags, error) {
	return store.GetUserAdminFlags(ctx, id)
}

// UpdateUserActive updates the is_active flag for a user.
func UpdateUserActive(ctx context.Context, id uint64, active bool) error {
	return store.UpdateUserActive(ctx, id, active)
}

// DeleteUserWithRelations removes a user and related access tokens / external accounts.
func DeleteUserWithRelations(ctx context.Context, id uint64) error {
	return store.DeleteUserWithRelations(ctx, id)
}

// CountUsersByUsername returns how many users share the username.
func CountUsersByUsername(ctx context.Context, username string) (int64, error) {
	return store.CountUsersByUsername(ctx, username)
}

// CountUsersByEmail returns how many users share the email.
func CountUsersByEmail(ctx context.Context, email string) (int64, error) {
	return store.CountUsersByEmail(ctx, email)
}

// CreateUser persists a new user record.
func CreateUser(ctx context.Context, user *User) error {
	return store.CreateUser(ctx, user)
}

// ListUsersByIDs loads users matching the given IDs.
func ListUsersByIDs(ctx context.Context, ids []uint64) ([]User, error) {
	return store.ListUsersByIDs(ctx, ids)
}

// ListUserIDsByUsernameContains returns user IDs whose username contains the given fragment.
func ListUserIDsByUsernameContains(ctx context.Context, username string) ([]uint64, error) {
	return store.ListUserIDsByUsernameContains(ctx, username)
}

// UpdateUserProfile persists only fields editable by the account owner.
func UpdateUserProfile(ctx context.Context, user *User) error {
	return store.UpdateUserProfile(ctx, user)
}

// UpdateAdminUser persists administrative edits and revokes tokens after credential or privilege changes.
func UpdateAdminUser(ctx context.Context, user *User, passwordHash string) error {
	return store.UpdateAdminUser(ctx, user, passwordHash)
}

// CreateUserFromOAuth creates a user from OAuth profile data and fills userOut.
// The local ID is generated independently of the provider's identity claims.
func CreateUserFromOAuth(ctx context.Context, userOut *User, oauthInfo *OAuthUserInfo) error {
	return store.CreateUserFromOAuth(ctx, userOut, oauthInfo)
}

// ListUsernamesMatchingBase returns usernames equal to base or prefixed with base+"-".
func ListUsernamesMatchingBase(ctx context.Context, base string) ([]string, error) {
	return store.ListUsernamesMatchingBase(ctx, base)
}

// GetActiveUserByID loads a user by ID who is active.
func GetActiveUserByID(ctx context.Context, id uint64) (User, error) {
	return store.GetActiveUserByID(ctx, id)
}

// GetUserByUsernameOrEmail loads a user by username or email.
func GetUserByUsernameOrEmail(ctx context.Context, input string) (User, error) {
	return store.GetUserByUsernameOrEmail(ctx, input)
}

// CountUsersByEmailExceptID counts users with the email excluding a given user id.
func CountUsersByEmailExceptID(ctx context.Context, email string, exceptID uint64) (int64, error) {
	return store.CountUsersByEmailExceptID(ctx, email, exceptID)
}

// UpdateUserLastLoginAt updates only last_login_at for a user.
func UpdateUserLastLoginAt(ctx context.Context, userID uint64, at time.Time) error {
	return store.UpdateUserLastLoginAt(ctx, userID, at)
}

// UpdateUserPassword updates only the password hash for a user.
func UpdateUserPassword(ctx context.Context, userID uint64, passwordHash string) error {
	return store.UpdateUserPassword(ctx, userID, passwordHash)
}

// UpdateUserPasswordAndRevokeTokens atomically updates the password hash and deletes all access tokens
// for the user.
func UpdateUserPasswordAndRevokeTokens(ctx context.Context, userID uint64, passwordHash string) error {
	return store.UpdateUserPasswordAndRevokeTokens(ctx, userID, passwordHash)
}

// RegisterUserWithChecks validates username/email uniqueness then creates the user.
func RegisterUserWithChecks(ctx context.Context, user *User) error {
	return store.RegisterUserWithChecks(ctx, user)
}
