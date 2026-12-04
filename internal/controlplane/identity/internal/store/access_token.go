// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package store

import (
	"context"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
)

// ListAccessTokensByUserID returns all access tokens for a user ordered by created_at desc.
func ListAccessTokensByUserID(ctx context.Context, userID uint64) ([]AccessToken, error) {
	var rows []accessTokenRow
	if err := db.DB(ctx).Where("user_id = ?", userID).Order("created_at desc").Find(&rows).Error; err != nil {
		return nil, err
	}
	return convertValues(rows, func(r *accessTokenRow) AccessToken {
		return *(*AccessToken)(r)
	}), nil
}

// CountAccessTokensByUserID returns how many access tokens a user owns.
func CountAccessTokensByUserID(ctx context.Context, userID uint64) (int64, error) {
	var count int64
	if err := db.DB(ctx).Model(&accessTokenRow{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// CreateAccessToken inserts a new access token record.
func CreateAccessToken(ctx context.Context, record *AccessToken) error {
	return db.DB(ctx).Create((*accessTokenRow)(record)).Error
}

// GetAccessTokenByIDAndUserID loads a token owned by the given user.
func GetAccessTokenByIDAndUserID(ctx context.Context, id, userID uint64) (AccessToken, error) {
	var row accessTokenRow
	if err := db.DB(ctx).Where("id = ? AND user_id = ?", id, userID).First(&row).Error; err != nil {
		return AccessToken{}, err
	}
	return AccessToken(row), nil
}

// DeleteAccessTokenForUser deletes a token if it belongs to the user.
// Returns the number of rows affected.
func DeleteAccessTokenForUser(ctx context.Context, id, userID uint64) (int64, error) {
	tx := db.DB(ctx).Where("id = ? AND user_id = ?", id, userID).Delete(&accessTokenRow{})
	return tx.RowsAffected, tx.Error
}

// GetAccessTokenByHash loads an access token by its token hash.
func GetAccessTokenByHash(ctx context.Context, tokenHash string) (AccessToken, error) {
	var row accessTokenRow
	if err := db.DB(ctx).Where("token_hash = ?", tokenHash).First(&row).Error; err != nil {
		return AccessToken{}, err
	}
	return AccessToken(row), nil
}

// SaveAccessToken persists all fields of an existing access token.
func SaveAccessToken(ctx context.Context, record *AccessToken) error {
	return db.DB(ctx).Save((*accessTokenRow)(record)).Error
}

// DeleteAccessTokensByUserID deletes all access tokens for a user.
func DeleteAccessTokensByUserID(ctx context.Context, userID uint64) error {
	return db.DB(ctx).Where("user_id = ?", userID).Delete(&accessTokenRow{}).Error
}
