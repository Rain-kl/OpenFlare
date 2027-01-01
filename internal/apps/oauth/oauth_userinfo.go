// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"

	"golang.org/x/oauth2"
)

func uniqueUsername(ctx context.Context, base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "user"
	}

	existingUsernames, err := identity.ListUsernamesMatchingBase(ctx, base)
	if err != nil {
		return "", err
	}

	// 将现有的用户名放入 map 中，以便 O(1) 查找
	exists := make(map[string]bool, len(existingUsernames))
	for _, u := range existingUsernames {
		exists[strings.ToLower(u)] = true
	}

	// 检查 base 是否被占用
	if !exists[strings.ToLower(base)] {
		return base, nil
	}

	// 顺序查找第一个可用的带后缀用户名
	for i := 1; i <= 1000; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !exists[strings.ToLower(candidate)] {
			return candidate, nil
		}
	}

	return "", errors.New(errUsernameGenerateFailed)
}

func buildOAuthUserInfo(ctx context.Context, source *identity.AuthSource, code, nonce, redirectURL, codeVerifier string) (*identity.OAuthUserInfo, error) {
	userInfo := &identity.OAuthUserInfo{Active: true}
	if err := exchangeOIDCClaims(ctx, source, code, nonce, redirectURL, codeVerifier, userInfo); err != nil {
		return nil, err
	}
	applyUserInfoFallbacks(userInfo)
	return userInfo, nil
}

// Site access needs the original signed claims, before any platform username fallbacks.
func exchangeOIDCClaims(ctx context.Context, source *identity.AuthSource, code, nonce, redirectURL, codeVerifier string, claims any) error {
	authConfig, verifier, err := buildOAuthConfig(ctx, source, redirectURL)
	if err != nil {
		return err
	}
	token, err := authConfig.Exchange(ctx, code, oauth2.VerifierOption(codeVerifier))
	if err != nil {
		return err
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return errors.New(errIDTokenVerifyFailed)
	}
	idToken, err := verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return fmt.Errorf(errIDTokenVerifyFailedFormat, errIDTokenVerifyFailed, err)
	}
	if nonce == "" || idToken.Nonce != nonce {
		return errors.New(errNonceMismatch)
	}
	return idToken.Claims(claims)
}

func applyUserInfoFallbacks(userInfo *identity.OAuthUserInfo) {
	if userInfo.Username == "" && userInfo.PreferredUsername != "" {
		userInfo.Username = userInfo.PreferredUsername
	}
	if userInfo.Username == "" && userInfo.Email != "" {
		userInfo.Username = strings.Split(userInfo.Email, "@")[0]
	}
	if userInfo.Username == "" && userInfo.Sub != "" {
		userInfo.Username = userInfo.Sub
	}
	if userInfo.Name == "" {
		userInfo.Name = userInfo.Username
	}
}

func normalizeOAuthUserInfo(userInfo *identity.OAuthUserInfo) error {
	userInfo.Username = strings.TrimSpace(userInfo.Username)
	userInfo.PreferredUsername = strings.TrimSpace(userInfo.PreferredUsername)
	userInfo.Email = strings.TrimSpace(userInfo.Email)
	userInfo.Name = strings.TrimSpace(userInfo.Name)
	userInfo.AvatarURL = strings.TrimSpace(userInfo.AvatarURL)

	applyUserInfoFallbacks(userInfo)
	if userInfo.Username == "" {
		return errors.New(errUsernameFromSourceFailed)
	}
	if !userInfo.Active {
		userInfo.Active = true
	}
	return nil
}

func buildCallbackResult(user *identity.User, status string) OAuthCallbackResult {
	result := OAuthCallbackResult{Status: status}
	if user != nil {
		info := BuildBasicUserInfo(user, false)
		result.User = &info
	}
	return result
}
