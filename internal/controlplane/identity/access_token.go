// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity/internal/store"
)

// ListAccessTokensByUserID returns all access tokens for a user ordered by created_at desc.
func ListAccessTokensByUserID(ctx context.Context, userID uint64) ([]AccessToken, error) {
	return store.ListAccessTokensByUserID(ctx, userID)
}

// CountAccessTokensByUserID returns how many access tokens a user owns.
func CountAccessTokensByUserID(ctx context.Context, userID uint64) (int64, error) {
	return store.CountAccessTokensByUserID(ctx, userID)
}

// CreateAccessToken inserts a new access token record.
func CreateAccessToken(ctx context.Context, record *AccessToken) error {
	return store.CreateAccessToken(ctx, record)
}

// GetAccessTokenByIDAndUserID loads a token owned by the given user.
func GetAccessTokenByIDAndUserID(ctx context.Context, id, userID uint64) (AccessToken, error) {
	return store.GetAccessTokenByIDAndUserID(ctx, id, userID)
}

// DeleteAccessTokenForUser deletes a token if it belongs to the user.
// Returns the number of rows affected.
func DeleteAccessTokenForUser(ctx context.Context, id, userID uint64) (int64, error) {
	return store.DeleteAccessTokenForUser(ctx, id, userID)
}

// GetAccessTokenByHash loads an access token by its token hash.
func GetAccessTokenByHash(ctx context.Context, tokenHash string) (AccessToken, error) {
	return store.GetAccessTokenByHash(ctx, tokenHash)
}

// RotateAccessToken replaces the hash of an existing token if it has not changed.
func RotateAccessToken(ctx context.Context, record *AccessToken, previousHash string) error {
	return store.RotateAccessToken(ctx, record, previousHash)
}

// DeleteAccessTokensByUserID deletes all access tokens for a user.
func DeleteAccessTokensByUserID(ctx context.Context, userID uint64) error {
	return store.DeleteAccessTokensByUserID(ctx, userID)
}

// GenerateTokenString generates a cryptographically random API access token.
func GenerateTokenString() (string, error) {
	return store.GenerateTokenString()
}

// HashToken computes the SHA-256 hex digest used for storage and lookup.
func HashToken(token string) string {
	return store.HashToken(token)
}

// MaskTokenString produces a redacted token preview keeping the prefix and last four chars.
func MaskTokenString(token string) string {
	return store.MaskTokenString(token)
}
