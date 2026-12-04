// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package identity

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// ListAccessTokensByUserID returns all access tokens for a user ordered by created_at desc.
func ListAccessTokensByUserID(ctx context.Context, userID uint64) ([]model.AccessToken, error) {
	return store.ListAccessTokensByUserID(ctx, userID)
}

// CountAccessTokensByUserID returns how many access tokens a user owns.
func CountAccessTokensByUserID(ctx context.Context, userID uint64) (int64, error) {
	return store.CountAccessTokensByUserID(ctx, userID)
}

// CreateAccessToken inserts a new access token record.
func CreateAccessToken(ctx context.Context, record *model.AccessToken) error {
	return store.CreateAccessToken(ctx, record)
}

// GetAccessTokenByIDAndUserID loads a token owned by the given user.
func GetAccessTokenByIDAndUserID(ctx context.Context, id, userID uint64) (model.AccessToken, error) {
	return store.GetAccessTokenByIDAndUserID(ctx, id, userID)
}

// DeleteAccessTokenForUser deletes a token if it belongs to the user.
// Returns the number of rows affected.
func DeleteAccessTokenForUser(ctx context.Context, id, userID uint64) (int64, error) {
	return store.DeleteAccessTokenForUser(ctx, id, userID)
}

// GetAccessTokenByHash loads an access token by its token hash.
func GetAccessTokenByHash(ctx context.Context, tokenHash string) (model.AccessToken, error) {
	return store.GetAccessTokenByHash(ctx, tokenHash)
}

// SaveAccessToken persists all fields of an existing access token.
func SaveAccessToken(ctx context.Context, record *model.AccessToken) error {
	return store.SaveAccessToken(ctx, record)
}

// DeleteAccessTokensByUserID deletes all access tokens for a user.
func DeleteAccessTokensByUserID(ctx context.Context, userID uint64) error {
	return store.DeleteAccessTokensByUserID(ctx, userID)
}
