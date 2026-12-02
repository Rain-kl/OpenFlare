// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package user

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

const minPasswordLength = 8

// listUsersRequest 用户列表查询请求
type listUsersRequest struct {
	Page     int     `form:"page" binding:"min=1"`
	PageSize int     `form:"page_size" binding:"min=1,max=100"`
	UserID   *uint64 `form:"user_id" binding:"omitempty,gt=0"`
	Username string  `form:"username"`
	Email    string  `form:"email"`
}

type user struct {
	ID          uint64    `json:"id,string"`
	Username    string    `json:"username"`
	Nickname    string    `json:"nickname"`
	Email       string    `json:"email"`
	AvatarURL   string    `json:"avatar_url"`
	IsActive    bool      `json:"is_active"`
	IsAdmin     bool      `json:"is_admin"`
	Bio         string    `json:"bio"`
	Phone       string    `json:"phone"`
	Gender      string    `json:"gender"`
	Website     string    `json:"website"`
	Location    string    `json:"location"`
	LastLoginAt time.Time `json:"last_login_at"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// listUsersResponse 用户列表响应
type listUsersResponse struct {
	Users []user `json:"users"`
	Total int64  `json:"total"`
}

// updateUserStatusRequest 更新用户状态请求
type updateUserStatusRequest struct {
	IsActive bool `json:"is_active"`
}

// createUserRequest 创建用户请求
type createUserRequest struct {
	Username string `json:"username" binding:"required,min=3,max=64"`
	Password string `json:"password" binding:"required,min=8,max=64"`
	Nickname string `json:"nickname" binding:"omitempty,max=64"`
	Email    string `json:"email" binding:"required,email,max=255"`
	IsActive bool   `json:"is_active"`
	IsAdmin  bool   `json:"is_admin"`
}

// updateUserRequest 更新用户信息请求
type updateUserRequest struct {
	Nickname string `json:"nickname" binding:"max=64"`
	Email    string `json:"email" binding:"required,email,max=255"`
	IsAdmin  bool   `json:"is_admin"`
	Password string `json:"password" binding:"omitempty,min=8,max=64"`
}

type updateUserParam struct {
	ID       uint64
	Nickname string
	Email    string
	IsAdmin  bool
	Password string
}

func toUser(u model.User) user {
	return user{
		ID:          u.ID,
		Username:    u.Username,
		Nickname:    u.Nickname,
		Email:       u.Email,
		AvatarURL:   u.AvatarURL,
		IsActive:    u.IsActive,
		IsAdmin:     u.IsAdmin,
		Bio:         u.Bio,
		Phone:       u.Phone,
		Gender:      u.Gender,
		Website:     u.Website,
		Location:    u.Location,
		LastLoginAt: u.LastLoginAt,
		CreatedAt:   u.CreatedAt,
		UpdatedAt:   u.UpdatedAt,
	}
}

func loadUserTokensBestEffort(ctx context.Context, userID uint64, shouldLoad bool) []model.AccessToken {
	if !shouldLoad {
		return nil
	}
	tokens, err := repository.ListAccessTokensByUserID(ctx, userID)
	if err != nil {
		logger.WarnF(ctx, "[AdminUser] Failed to load access tokens for cache invalidation (user=%d): %v", userID, err)
		return nil
	}
	return tokens
}

func invalidateUserAndTokensCache(ctx context.Context, userID uint64, tokens []model.AccessToken) {
	oauth.InvalidateCachedUser(ctx, userID)
	for _, token := range tokens {
		oauth.InvalidateCachedToken(ctx, token.TokenHash)
	}
}

func listUsers(ctx context.Context, req listUsersRequest) (listUsersResponse, error) {
	total, modelUsers, err := repository.ListAdminUsers(ctx, repository.AdminUserListFilter{
		UserID:   req.UserID,
		Username: strings.TrimSpace(req.Username),
		Email:    strings.TrimSpace(req.Email),
		Page:     req.Page,
		PageSize: req.PageSize,
	})
	if err != nil {
		logger.ErrorF(ctx, "[AdminUser] Failed to list admin users: %v", err)
		return listUsersResponse{}, internalError(listUsersFailed)
	}

	users := make([]user, 0, len(modelUsers))
	for _, modelUser := range modelUsers {
		users = append(users, toUser(modelUser))
	}
	return listUsersResponse{
		Users: users,
		Total: total,
	}, nil
}

func getUserDetail(ctx context.Context, id uint64) (user, error) {
	targetUser, err := repository.GetAdminUserDetail(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return user{}, notFoundError(userNotFound)
		}
		logger.ErrorF(ctx, "[AdminUser] Failed to get user %d detail: %v", id, err)
		return user{}, internalError(internalServerError)
	}
	return toUser(targetUser), nil
}

func updateUserStatus(ctx context.Context, id uint64, active bool) error {
	flags, err := repository.GetUserAdminFlags(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return notFoundError(userNotFound)
		}
		logger.ErrorF(ctx, "[AdminUser] Failed to load user %d admin flags: %v", id, err)
		return internalError(updateUserFailed)
	}
	if !active && flags.IsAdmin {
		return forbiddenError(cannotDisable)
	}

	tokens := loadUserTokensBestEffort(ctx, id, !active)
	if err := repository.UpdateUserActive(ctx, id, active); err != nil {
		logger.ErrorF(ctx, "[AdminUser] Failed to update status for user %d: %v", id, err)
		return internalError(updateUserFailed)
	}

	invalidateUserAndTokensCache(ctx, id, tokens)
	return nil
}

func deleteUser(ctx context.Context, currentUserID, targetID uint64) error {
	if currentUserID == targetID {
		return forbiddenError(cannotDeleteSelf)
	}
	flags, err := repository.GetUserAdminFlags(ctx, targetID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return notFoundError(userNotFound)
		}
		logger.ErrorF(ctx, "[AdminUser] Failed to load user %d admin flags for delete: %v", targetID, err)
		return internalError(deleteUserFailed)
	}
	if flags.IsAdmin {
		return forbiddenError(cannotDelete)
	}

	tokens := loadUserTokensBestEffort(ctx, targetID, true)
	if err := repository.DeleteUserWithRelations(ctx, targetID); err != nil {
		logger.ErrorF(ctx, "[AdminUser] Failed to delete user %d: %v", targetID, err)
		return internalError(deleteUserFailed)
	}

	invalidateUserAndTokensCache(ctx, targetID, tokens)
	return nil
}

func createUser(ctx context.Context, req createUserRequest) (user, error) {
	req.Username = strings.TrimSpace(req.Username)
	req.Nickname = strings.TrimSpace(req.Nickname)
	req.Password = strings.TrimSpace(req.Password)
	req.Email = strings.TrimSpace(req.Email)

	if req.Username == "" {
		return user{}, badRequestError(usernameRequired)
	}
	if req.Email == "" {
		return user{}, badRequestError(emailRequired)
	}
	if len(req.Password) < minPasswordLength {
		return user{}, badRequestError(passwordTooShort)
	}

	count, err := repository.CountUsersByUsername(ctx, req.Username)
	if err != nil {
		logger.ErrorF(ctx, "[AdminUser] Failed to check username uniqueness (%q): %v", req.Username, err)
		return user{}, internalError(createUserFailed)
	}
	if count > 0 {
		return user{}, badRequestError(usernameExists)
	}

	emailCount, err := repository.CountUsersByEmail(ctx, req.Email)
	if err != nil {
		logger.ErrorF(ctx, "[AdminUser] Failed to check email uniqueness (%q): %v", req.Email, err)
		return user{}, internalError(createUserFailed)
	}
	if emailCount > 0 {
		return user{}, badRequestError(emailExists)
	}

	newUser := model.User{
		ID:          idgen.NextUint64ID(),
		Username:    req.Username,
		Nickname:    req.Nickname,
		Email:       req.Email,
		IsActive:    req.IsActive,
		IsAdmin:     req.IsAdmin,
		LastLoginAt: time.Time{},
	}
	if newUser.Nickname == "" {
		newUser.Nickname = req.Username
	}
	if err := newUser.SetEncryptedPassword(req.Password); err != nil {
		logger.ErrorF(ctx, "[AdminUser] Failed to encrypt password for created user %q: %v", req.Username, err)
		return user{}, internalError(createUserFailed)
	}
	if err := repository.CreateUser(ctx, &newUser); err != nil {
		logger.ErrorF(ctx, "[AdminUser] Failed to create user %q: %v", req.Username, err)
		return user{}, internalError(createUserFailed)
	}
	return toUser(newUser), nil
}

func updateUser(ctx context.Context, currentUserID uint64, param updateUserParam) error {
	param.Nickname = strings.TrimSpace(param.Nickname)
	param.Email = strings.TrimSpace(param.Email)
	param.Password = strings.TrimSpace(param.Password)

	if param.Email == "" {
		return badRequestError(emailRequired)
	}

	targetUser, err := repository.GetAdminUserDetail(ctx, param.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return notFoundError(userNotFound)
		}
		logger.ErrorF(ctx, "[AdminUser] Failed to load user %d for update: %v", param.ID, err)
		return internalError(updateUserInfoFailed)
	}

	// 不能撤销当前登录用户的管理员权限
	if currentUserID == param.ID && !param.IsAdmin && targetUser.IsAdmin {
		return forbiddenError(cannotRevokeSelfAdmin)
	}

	// 如果修改了邮箱，检查邮箱是否被其他用户占用
	if targetUser.Email != param.Email {
		count, err := repository.CountUsersByEmailExceptID(ctx, param.Email, param.ID)
		if err != nil {
			logger.ErrorF(ctx, "[AdminUser] Failed to check duplicate email on update (user=%d): %v", param.ID, err)
			return internalError(updateUserInfoFailed)
		}
		if count > 0 {
			return badRequestError(emailExists)
		}
	}

	// 密码强度校验（如果输入了新密码）
	if param.Password != "" && len(param.Password) < minPasswordLength {
		return badRequestError(passwordTooShort)
	}

	// 是否需要撤销 Token (重置密码或取消管理员)
	needRevokeTokens := (param.Password != "") || (targetUser.IsAdmin && !param.IsAdmin)
	tokens := loadUserTokensBestEffort(ctx, param.ID, needRevokeTokens)

	targetUser.Nickname = param.Nickname
	if targetUser.Nickname == "" {
		targetUser.Nickname = targetUser.Username
	}
	targetUser.Email = param.Email
	targetUser.IsAdmin = param.IsAdmin

	if param.Password != "" {
		if err := targetUser.SetEncryptedPassword(param.Password); err != nil {
			logger.ErrorF(ctx, "[AdminUser] Failed to encrypt password on update (user=%d): %v", param.ID, err)
			return internalError(updateUserInfoFailed)
		}
	}

	if err := repository.UpdateUser(ctx, &targetUser); err != nil {
		logger.ErrorF(ctx, "[AdminUser] Failed to update user %d: %v", param.ID, err)
		return internalError(updateUserInfoFailed)
	}

	invalidateUserAndTokensCache(ctx, param.ID, tokens)
	return nil
}
