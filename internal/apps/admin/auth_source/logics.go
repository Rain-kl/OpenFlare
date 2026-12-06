// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package auth_source

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin"
	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

// AuthSource exposes identity.AuthSource for Swagger schema generation.
type AuthSource = identity.AuthSource // @name model.AuthSource

// AuthSourceRequest 创建或更新认证源的请求参数
type AuthSourceRequest struct {
	Name               string `json:"name"`
	Type               string `json:"type"`
	DisplayName        string `json:"display_name"`
	IsActive           bool   `json:"is_active"`
	ClientID           string `json:"client_id"`
	ClientSecret       string `json:"client_secret"`
	OpenIDDiscoveryURL string `json:"openid_discovery_url"`
	Scopes             string `json:"scopes"`
	IconURL            string `json:"icon_url"`
}

// ToggleAuthSourceRequest 切换认证源启用状态的请求参数
type ToggleAuthSourceRequest struct {
	IsActive bool `json:"is_active"`
}

func buildAuthSourceModel(id uint64, req AuthSourceRequest) identity.AuthSource {
	return identity.AuthSource{
		ID:                 id,
		Name:               req.Name,
		Type:               req.Type,
		DisplayName:        req.DisplayName,
		IsActive:           req.IsActive,
		ClientID:           req.ClientID,
		ClientSecret:       req.ClientSecret,
		OpenIDDiscoveryURL: req.OpenIDDiscoveryURL,
		Scopes:             req.Scopes,
		IconURL:            req.IconURL,
	}
}

func resolveSourceID(ctx context.Context, rawID string) (uint64, error) {
	raw := strings.TrimSpace(rawID)
	if raw == "" {
		return 0, badRequestError(admin.InvalidAuthSourceID)
	}
	source, err := identity.GetAuthSourceByName(ctx, raw)
	if err == nil {
		return source.ID, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		logger.WarnF(ctx, "[AuthSource] Lookup by name %q failed: %v", raw, err)
	}

	id, parseErr := strconv.ParseUint(raw, 10, 64)
	if parseErr != nil || id == 0 {
		return 0, badRequestError(admin.InvalidAuthSourceID)
	}
	return id, nil
}

func invalidateAuthSourceCaches(ctx context.Context, discoveryURLs ...string) {
	for _, discoveryURL := range discoveryURLs {
		if strings.TrimSpace(discoveryURL) != "" {
			oauth.InvalidateOIDCProviderCache(discoveryURL)
		}
	}
	if err := identity.InvalidateAuthSourceCache(ctx); err != nil {
		logger.WarnF(ctx, "[AuthSource] Failed to invalidate auth source cache: %v", err)
	}
}

func mapMutationError(ctx context.Context, action string, err error, fallbackMsg string) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return badRequestError(errAuthSourceNotFound)
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(strings.ToLower(err.Error()), "unique") {
		return badRequestError(errAuthSourceAlreadyExists)
	}
	logger.ErrorF(ctx, "[AuthSource] %s failed: %v", action, err)
	return badRequestError(fallbackMsg)
}

func listAuthSources(ctx context.Context) ([]identity.AuthSource, error) {
	sources, err := identity.GetAuthSources(ctx)
	if err != nil {
		logger.ErrorF(ctx, "[AuthSource] Failed to list auth sources: %v", err)
		return nil, internalError(errAuthSourceListFailed)
	}
	return sources, nil
}

func createAuthSource(ctx context.Context, req AuthSourceRequest) (identity.AuthSource, error) {
	source := buildAuthSourceModel(0, req)
	if err := source.Validate(); err != nil {
		return identity.AuthSource{}, badRequestError(err.Error())
	}
	if err := identity.CreateAuthSource(ctx, &source); err != nil {
		return identity.AuthSource{}, mapMutationError(ctx, "create", err, errAuthSourceCreateFailed)
	}
	invalidateAuthSourceCaches(ctx)
	source.Sanitize()
	return source, nil
}

func updateAuthSource(ctx context.Context, rawID string, req AuthSourceRequest) (*identity.AuthSource, error) {
	id, err := resolveSourceID(ctx, rawID)
	if err != nil {
		return nil, err
	}

	existing, err := identity.GetAuthSourceByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, badRequestError(errAuthSourceNotFound)
		}
		logger.ErrorF(ctx, "[AuthSource] Failed to load existing source %d: %v", id, err)
		return nil, internalError(errAuthSourceUpdateFailed)
	}

	source := buildAuthSourceModel(id, req)
	keepSecret := strings.TrimSpace(source.ClientSecret) == ""
	if keepSecret {
		source.ClientSecret = existing.ClientSecret
	}
	if err := source.Validate(); err != nil {
		return nil, badRequestError(err.Error())
	}

	if err := identity.UpdateAuthSource(ctx, &source, keepSecret); err != nil {
		return nil, mapMutationError(ctx, "update", err, errAuthSourceUpdateFailed)
	}

	// Discovery URL 可能已变更，清除旧、新 discovery URL 对应的 provider 与认证源缓存
	invalidateAuthSourceCaches(ctx, existing.OpenIDDiscoveryURL, req.OpenIDDiscoveryURL)

	updated, err := identity.GetAuthSourceByID(ctx, id)
	if err != nil {
		logger.ErrorF(ctx, "[AuthSource] Failed to reload updated source %d: %v", id, err)
		return nil, internalError(errAuthSourceUpdateFailed)
	}
	updated.Sanitize()
	return updated, nil
}

func toggleAuthSource(ctx context.Context, rawID string, isActive bool) error {
	id, err := resolveSourceID(ctx, rawID)
	if err != nil {
		return err
	}
	source, err := identity.GetAuthSourceByID(ctx, id)
	if err != nil {
		return mapMutationError(ctx, "toggle lookup", err, errAuthSourceToggleFailed)
	}
	source.IsActive = isActive
	if err := source.Validate(); err != nil {
		return badRequestError(err.Error())
	}

	if err := identity.ToggleAuthSource(ctx, id, isActive); err != nil {
		return mapMutationError(ctx, "toggle", err, errAuthSourceToggleFailed)
	}
	invalidateAuthSourceCaches(ctx)
	return nil
}

func deleteAuthSource(ctx context.Context, rawID string) error {
	id, err := resolveSourceID(ctx, rawID)
	if err != nil {
		return err
	}
	existing, err := identity.GetAuthSourceByID(ctx, id)
	if err != nil {
		return mapMutationError(ctx, "delete lookup", err, errAuthSourceDeleteFailed)
	}
	if err := identity.DeleteAuthSource(ctx, id); err != nil {
		return mapMutationError(ctx, "delete", err, errAuthSourceDeleteFailed)
	}
	invalidateAuthSourceCaches(ctx, existing.OpenIDDiscoveryURL)
	return nil
}
