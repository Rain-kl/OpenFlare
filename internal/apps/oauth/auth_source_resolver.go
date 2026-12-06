// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
)

func isOIDCLoginEnabled(ctx context.Context) bool {
	enabled, err := settings.GetBoolByKey(ctx, model.ConfigKeyOIDCLoginEnabled)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[OAuth] Failed to read %s, defaulting to enabled: %v", model.ConfigKeyOIDCLoginEnabled, err)
		}
		return true
	}
	return enabled
}

func resolveAuthSource(ctx context.Context, sourceName string) (*identity.AuthSource, error) {
	name := strings.TrimSpace(strings.ToLower(sourceName))
	if name == "" {
		sources, err := identity.GetActiveAuthSourcesCached(ctx)
		if err != nil {
			logger.ErrorF(ctx, "[OAuth] Failed to list active auth sources: %v", err)
			return nil, internalError(errOAuthAuthorizeURLFailed)
		}
		if len(sources) == 0 {
			return nil, badRequestError(errNoActiveAuthSource)
		}
		source, err := identity.GetAuthSourceByNameCached(ctx, sources[0].Name)
		if err != nil {
			logger.WarnF(ctx, "[OAuth] Failed to load active auth source %s: %v", sources[0].Name, err)
			return nil, badRequestError(errAuthSourceNotFound)
		}
		return source, nil
	}

	source, err := identity.GetAuthSourceByNameCached(ctx, name)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[OAuth] Failed to load auth source %s: %v", name, err)
		}
		return nil, badRequestError(errAuthSourceNotFound)
	}
	return source, nil
}

func activeLoginSources(ctx context.Context) []AuthSourceView {
	if !isOIDCLoginEnabled(ctx) {
		return nil
	}

	dbSources, err := identity.GetActiveAuthSourcesCached(ctx)
	if err != nil {
		logger.WarnF(ctx, "[OAuth] Failed to load active login sources: %v", err)
		return nil
	}
	sources := make([]AuthSourceView, 0, len(dbSources))
	for _, source := range dbSources {
		sources = append(sources, AuthSourceView{
			ID:                     source.ID,
			Name:                   source.Name,
			Type:                   source.Type,
			DisplayName:            source.DisplayName,
			IsActive:               source.IsActive,
			IconURL:                source.IconURL,
			ClientSecretConfigured: source.ClientSecretConfigured,
		})
	}
	return sources
}

func getFrontendLoginRedirectURL(ctx context.Context) (string, error) {
	sc, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyServerAddress)
	if err != nil || strings.TrimSpace(sc.Value) == "" {
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[OAuth] Failed to read %s: %v", model.ConfigKeyServerAddress, err)
		}
		return "", badRequestError(errServerAddressMissing)
	}
	return strings.TrimRight(sc.Value, "/") + "/login", nil
}

func buildOAuthConfig(ctx context.Context, source *identity.AuthSource, redirectURL string) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	if source == nil {
		return nil, nil, badRequestError(errAuthSourceRequired)
	}

	if source.OpenIDDiscoveryURL == "" {
		return nil, nil, badRequestError(errDiscoveryURLRequired)
	}

	issuer := NormalizeOIDCIssuer(source.OpenIDDiscoveryURL)

	// 使用进程级缓存获取 provider，避免每次调用都向 issuer 发起
	// /.well-known/openid-configuration HTTP 请求。
	provider, err := globalOIDCProviderCache.get(ctx, issuer)
	if err != nil {
		logger.ErrorF(ctx, "[OAuth] Failed to discover OIDC provider (%s): %v", issuer, err)
		return nil, nil, err
	}
	verifier := provider.Verifier(&oidc.Config{ClientID: source.ClientID})
	scopes := strings.Fields(source.Scopes)
	if len(scopes) == 0 {
		scopes = []string{oidc.ScopeOpenID, "profile", "email"}
	}
	if !slices.Contains(scopes, oidc.ScopeOpenID) {
		scopes = append([]string{oidc.ScopeOpenID}, scopes...)
	}

	return &oauth2.Config{
		ClientID:     source.ClientID,
		ClientSecret: source.ClientSecret,
		RedirectURL:  redirectURL,
		Scopes:       scopes,
		Endpoint:     provider.Endpoint(),
	}, verifier, nil
}
