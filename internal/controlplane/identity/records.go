// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/listener"
)

// AuthSourceTypeOIDC identifies OIDC authentication sources.
const AuthSourceTypeOIDC = store.AuthSourceTypeOIDC

// OAuthUserInfo describes external identity claims returned by OIDC/UserInfo endpoints.
type OAuthUserInfo = store.OAuthUserInfo

// User represents a local platform account.
type User = store.User

// AuthSource represents a configured external authentication provider.
type AuthSource = store.AuthSource // @name model.AuthSource

// ExternalAccount binds a local account to a third-party authentication provider identity.
type ExternalAccount = store.ExternalAccount

// ExternalAccountView describes a sanitized external provider link returned to the client.
type ExternalAccountView = store.ExternalAccountView // @name model.ExternalAccountView

// AccessToken represents a personal API access token.
type AccessToken = store.AccessToken // @name model.AccessToken

// AdminRef converts a user into a minimal domain-event actor reference for listener emissions.
func AdminRef(user *User) *listener.AdminUserRef {
	if user == nil {
		return nil
	}
	return &listener.AdminUserRef{
		ID:       user.ID,
		Username: user.Username,
		Nickname: user.Nickname,
		Email:    user.Email,
		IsAdmin:  user.IsAdmin,
	}
}
