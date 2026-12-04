// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package identity

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// GetAuthSources 获取所有认证源（已脱敏）
func GetAuthSources(ctx context.Context) ([]model.AuthSource, error) {
	return store.GetAuthSources(ctx)
}

// GetActiveAuthSources 获取所有已启用的认证源（已脱敏）
func GetActiveAuthSources(ctx context.Context) ([]model.AuthSource, error) {
	return store.GetActiveAuthSources(ctx)
}

// GetAuthSourceByID 根据 ID 获取认证源
func GetAuthSourceByID(ctx context.Context, id uint64) (*model.AuthSource, error) {
	return store.GetAuthSourceByID(ctx, id)
}

// GetAuthSourceByName 根据名称获取认证源（名称比较不区分大小写）
func GetAuthSourceByName(ctx context.Context, name string) (*model.AuthSource, error) {
	return store.GetAuthSourceByName(ctx, name)
}

// CreateAuthSource 创建认证源
func CreateAuthSource(ctx context.Context, source *model.AuthSource) error {
	return store.CreateAuthSource(ctx, source)
}

// UpdateAuthSource 更新认证源，keepSecret 为 true 时保留原密钥
func UpdateAuthSource(ctx context.Context, source *model.AuthSource, keepSecret bool) error {
	return store.UpdateAuthSource(ctx, source, keepSecret)
}

// ToggleAuthSource 切换认证源启用状态
func ToggleAuthSource(ctx context.Context, id uint64, isActive bool) error {
	return store.ToggleAuthSource(ctx, id, isActive)
}

// DeleteAuthSource 删除认证源及其关联的外部帐号绑定
func DeleteAuthSource(ctx context.Context, id uint64) error {
	return store.DeleteAuthSource(ctx, id)
}

// FindExternalAccount 查找外部帐号绑定记录
func FindExternalAccount(ctx context.Context, sourceID uint64, externalID string) (*model.ExternalAccount, error) {
	return store.FindExternalAccount(ctx, sourceID, externalID)
}

// BindExternalAccount 绑定外部帐号（已存在时更新用户名和邮箱）
func BindExternalAccount(ctx context.Context, account *model.ExternalAccount) error {
	return store.BindExternalAccount(ctx, account)
}

// ListExternalAccountsByUserID 获取指定用户的所有外部帐号绑定视图
func ListExternalAccountsByUserID(ctx context.Context, userID uint64) ([]model.ExternalAccountView, error) {
	return store.ListExternalAccountsByUserID(ctx, userID)
}

// DeleteExternalAccountForUser 删除指定用户的外部帐号绑定
func DeleteExternalAccountForUser(ctx context.Context, id uint64, userID uint64) error {
	return store.DeleteExternalAccountForUser(ctx, id, userID)
}
