// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SingleActiveAdminID returns the sole active non-system administrator ID when unambiguous.
func SingleActiveAdminID(ctx context.Context) (uint64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	const uniqueAdminQueryLimit = 2
	var ids []uint64
	err := conn.Model(&userRow{}).Where("is_active = ? AND is_admin = ? AND username <> ?", true, true, configTypeSystem).
		Limit(uniqueAdminQueryLimit).Pluck("id", &ids).Error
	if err != nil || len(ids) != 1 {
		return 0, err
	}
	return ids[0], nil
}

// ListActiveAdminIDs returns the IDs of all active non-system administrators ordered by ID ascending.
func ListActiveAdminIDs(ctx context.Context) ([]uint64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var ids []uint64
	if err := conn.Model(&userRow{}).
		Where("is_active = ? AND is_admin = ? AND username <> ?", true, true, configTypeSystem).
		Order("id ASC").
		Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

// GetUserByID loads an active user by ID.
func GetUserByID(ctx context.Context, id uint64) (User, error) {
	var user userRow
	if err := db.DB(ctx).Where("id = ?", id).First(&user).Error; err != nil {
		return User{}, err
	}
	return User(user), nil
}

// GetUserByUsername loads a user by username.
func GetUserByUsername(ctx context.Context, username string) (User, error) {
	var user userRow
	if err := db.DB(ctx).Where("username = ?", username).First(&user).Error; err != nil {
		return User{}, err
	}
	return User(user), nil
}

// GetSystemUser loads the built-in system user, or returns a synthetic fallback.
func GetSystemUser(ctx context.Context) User {
	var user userRow
	if err := db.DB(ctx).Where("username = ?", configTypeSystem).First(&user).Error; err == nil {
		return User(user)
	}
	return User{
		ID:       999,
		Username: configTypeSystem,
		Nickname: "System",
	}
}

// GetFirstAdminUser loads the earliest admin user.
func GetFirstAdminUser(ctx context.Context) (User, error) {
	var user userRow
	if err := db.DB(ctx).Where("is_admin = ?", true).Order("id asc").First(&user).Error; err != nil {
		return User{}, err
	}
	return User(user), nil
}

// AdminUserListFilter filters admin user list queries.
type AdminUserListFilter struct {
	UserID   *uint64
	Username string
	Email    string
	Page     int
	PageSize int
}

// ListAdminUsers returns paginated users for the admin console.
func ListAdminUsers(ctx context.Context, filter AdminUserListFilter) (int64, []User, error) {
	query := db.DB(ctx).Model(&userRow{})
	if filter.UserID != nil {
		query = query.Where("id = ?", *filter.UserID)
	}
	if filter.Username != "" {
		query = query.Where("username LIKE ? ESCAPE '\\'", util.EscapeLike(filter.Username)+"%")
	}
	if filter.Email != "" {
		query = query.Where("email LIKE ? ESCAPE '\\'", util.EscapeLike(filter.Email)+"%")
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return 0, nil, err
	}

	var rows []userRow
	offset := (filter.Page - 1) * filter.PageSize
	if err := query.
		Select("id, username, nickname, email, avatar_url, is_active, is_admin, last_login_at, created_at, updated_at").
		Order("id ASC").
		Offset(offset).
		Limit(filter.PageSize).
		Find(&rows).Error; err != nil {
		return 0, nil, err
	}
	return total, convertValues(rows, func(r *userRow) User { return User(*r) }), nil
}

// GetAdminUserDetail loads full user profile fields for admin detail view.
func GetAdminUserDetail(ctx context.Context, id uint64) (User, error) {
	var user userRow
	if err := db.DB(ctx).
		Select("id, username, nickname, email, avatar_url, is_active, is_admin, bio, phone, gender, website, location, last_login_at, created_at, updated_at").
		Where("id = ?", id).
		First(&user).Error; err != nil {
		return User{}, err
	}
	return User(user), nil
}

// UserAdminFlags stores minimal user authorization flags.
type UserAdminFlags struct {
	ID      uint64
	IsAdmin bool
}

// GetUserAdminFlags loads id and is_admin for authorization checks.
func GetUserAdminFlags(ctx context.Context, id uint64) (UserAdminFlags, error) {
	var flags UserAdminFlags
	if err := db.DB(ctx).
		Model(&userRow{}).
		Select("id, is_admin").
		Where("id = ?", id).
		First(&flags).Error; err != nil {
		return UserAdminFlags{}, err
	}
	return flags, nil
}

// UpdateUserActive updates the is_active flag for a user.
func UpdateUserActive(ctx context.Context, id uint64, active bool) error {
	return db.DB(ctx).Model(&userRow{}).Where("id = ?", id).Update("is_active", active).Error
}

// DeleteUserWithRelations removes a user and related access tokens / external accounts.
func DeleteUserWithRelations(ctx context.Context, id uint64) error {
	return db.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", id).Delete(&accessTokenRow{}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", id).Delete(&externalAccountRow{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", id).Delete(&userRow{}).Error
	})
}

// CountUsersByUsername returns how many users share the username.
func CountUsersByUsername(ctx context.Context, username string) (int64, error) {
	var count int64
	if err := db.DB(ctx).Model(&userRow{}).Where("username = ?", username).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// CountUsersByEmail returns how many users share the email.
func CountUsersByEmail(ctx context.Context, email string) (int64, error) {
	var count int64
	if err := db.DB(ctx).Model(&userRow{}).Where("email = ?", email).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// CreateUser persists a new user record.
func CreateUser(ctx context.Context, user *User) error {
	return db.DB(ctx).Create((*userRow)(user)).Error
}

// ListUsersByIDs loads users matching the given IDs.
func ListUsersByIDs(ctx context.Context, ids []uint64) ([]User, error) {
	if len(ids) == 0 {
		return []User{}, nil
	}
	var rows []userRow
	if err := db.DB(ctx).Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	return convertValues(rows, func(r *userRow) User { return User(*r) }), nil
}

// ListUserIDsByUsernameContains returns user IDs whose username contains the given fragment.
func ListUserIDsByUsernameContains(ctx context.Context, username string) ([]uint64, error) {
	if username == "" {
		return []uint64{}, nil
	}
	var userIDs []uint64
	if err := db.DB(ctx).Model(&userRow{}).
		Where("username LIKE ? ESCAPE '\\'", "%"+util.EscapeLike(username)+"%").
		Pluck("id", &userIDs).Error; err != nil {
		return nil, err
	}
	return userIDs, nil
}

// UpdateUserProfile persists only fields editable by the account owner.
func UpdateUserProfile(ctx context.Context, user *User) error {
	return db.DB(ctx).Model(&userRow{}).Where("id = ?", user.ID).
		Select("nickname", "email", "avatar_url", "bio", "phone", "gender", "website", "location").
		Updates((*userRow)(user)).Error
}

// UpdateAdminUser updates the editable fields and revokes tokens when credentials or privileges change.
func UpdateAdminUser(ctx context.Context, user *User, passwordHash string) error {
	return db.WithinTx(ctx, func(ctx context.Context) error {
		tx := db.DB(ctx)
		var current userRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "is_admin").First(&current, user.ID).Error; err != nil {
			return err
		}
		fields := []string{"nickname", "email", "is_admin"}
		update := userRow{Nickname: user.Nickname, Email: user.Email, IsAdmin: user.IsAdmin, Password: passwordHash}
		if passwordHash != "" {
			fields = append(fields, "password")
		}
		if err := tx.Model(&userRow{}).Where("id = ?", user.ID).Select(fields).Updates(&update).Error; err != nil {
			return err
		}
		if passwordHash == "" && (!current.IsAdmin || user.IsAdmin) {
			return nil
		}
		return DeleteAccessTokensByUserID(ctx, user.ID)
	})
}

// CreateUserFromOAuth creates a user from OAuth profile data and fills userOut.
// The local ID is generated independently of the provider's identity claims.
func CreateUserFromOAuth(ctx context.Context, userOut *User, oauthInfo *OAuthUserInfo) error {
	now := time.Now()
	newUser := userRow{
		ID:          idgen.NextUint64ID(),
		Username:    oauthInfo.Username,
		Nickname:    oauthInfo.Name,
		Email:       oauthInfo.Email,
		AvatarURL:   oauthInfo.AvatarURL,
		IsActive:    oauthInfo.Active,
		LastLoginAt: now,
		IsAdmin:     false,
	}
	if err := db.DB(ctx).Create(&newUser).Error; err != nil {
		return err
	}
	*userOut = User(newUser)
	return nil
}

// ListUsernamesMatchingBase returns usernames equal to base or prefixed with base+"-".
func ListUsernamesMatchingBase(ctx context.Context, base string) ([]string, error) {
	var names []string
	if err := db.DB(ctx).Model(&userRow{}).
		Where("username = ? OR username LIKE ? ESCAPE '\\'", base, util.EscapeLike(base)+"-%").
		Pluck("username", &names).Error; err != nil {
		return nil, err
	}
	return names, nil
}

// GetActiveUserByID loads a user by ID who is active.
func GetActiveUserByID(ctx context.Context, id uint64) (User, error) {
	return getActiveUserByID(db.DB(ctx), id)
}

func getActiveUserByID(conn *gorm.DB, id uint64) (User, error) {
	var user userRow
	if err := conn.Where("id = ? AND is_active = ?", id, true).First(&user).Error; err != nil {
		return User{}, err
	}
	return User(user), nil
}

// GetUserByUsernameOrEmail loads a user by username or email.
func GetUserByUsernameOrEmail(ctx context.Context, input string) (User, error) {
	var user userRow
	if err := db.DB(ctx).Where("username = ? OR email = ?", input, input).First(&user).Error; err != nil {
		return User{}, err
	}
	return User(user), nil
}

// CountUsersByEmailExceptID counts users with the email excluding a given user id.
func CountUsersByEmailExceptID(ctx context.Context, email string, exceptID uint64) (int64, error) {
	var count int64
	if err := db.DB(ctx).Model(&userRow{}).Where("email = ? AND id != ?", email, exceptID).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// UpdateUserLastLoginAt updates only last_login_at for a user.
func UpdateUserLastLoginAt(ctx context.Context, userID uint64, at time.Time) error {
	return db.DB(ctx).Model(&userRow{}).Where("id = ?", userID).Update("last_login_at", at).Error
}

// UpdateUserPassword updates only the password hash for a user.
func UpdateUserPassword(ctx context.Context, userID uint64, passwordHash string) error {
	return db.DB(ctx).Model(&userRow{}).Where("id = ?", userID).Update("password", passwordHash).Error
}

// UpdateUserPasswordAndRevokeTokens updates credentials and revokes tokens in one transaction.
func UpdateUserPasswordAndRevokeTokens(ctx context.Context, userID uint64, passwordHash string) error {
	return db.WithinTx(ctx, func(ctx context.Context) error {
		if err := UpdateUserPassword(ctx, userID, passwordHash); err != nil {
			return err
		}
		return DeleteAccessTokensByUserID(ctx, userID)
	})
}

// RegisterUserWithChecks validates username/email uniqueness then creates the user.
func RegisterUserWithChecks(ctx context.Context, user *User) error {
	var count int64
	if err := db.DB(ctx).Model(&userRow{}).Where("username = ?", user.Username).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return errors.New("username already exists")
	}
	if user.Email != "" {
		var emailCount int64
		if err := db.DB(ctx).Model(&userRow{}).Where("email = ?", user.Email).Count(&emailCount).Error; err != nil {
			return err
		}
		if emailCount > 0 {
			return errors.New("this email address is bound to another account")
		}
	}
	if user.ID == 0 {
		user.ID = idgen.NextUint64ID()
	}
	return db.DB(ctx).Create((*userRow)(user)).Error
}
