// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package cap provides CAPTCHA and proof-of-work (PoW) verification services.
package cap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/cap/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	pkgcap "github.com/Rain-kl/OpenFlare/pkg/cap"
)

const (
	redeemTokenIDLength  = 8  // 兑换 Token ID 字节长度
	redeemVerTokenLength = 15 // 兑换验证 Token 字节长度
	tokenPartsCount      = 2  // 兑换 Token 由两部分组成
	valuePartsCount      = 2  // 存储值由 scope 和过期时间组成
	challengeKeyPrefix   = "cap:challenge:"
)

// tokenStore is the minimal single-use state contract required by Cap.
type tokenStore interface {
	Set(context.Context, string, string, time.Duration) error
	GetAndDelete(context.Context, string) (string, bool, error)
}

// Manager orchestrates challenge generation and solution validation.
type Manager struct {
	secret []byte
	store  tokenStore
}

// NewManager creates a new CAPTCHA Manager.
func NewManager(secret []byte, store tokenStore) *Manager {
	return &Manager{
		secret: secret,
		store:  store,
	}
}

// Generate creates a challenge response.
func (m *Manager) Generate(ctx context.Context, scope string) (*pkgcap.ChallengeResponse, error) {
	settings, err := CurrentSettings(ctx)
	if err != nil {
		return nil, err
	}

	challengeConfig := pkgcap.ChallengeConfig{
		Count:      settings.ChallengeCount,
		Size:       settings.ChallengeSize,
		Difficulty: settings.ChallengeDifficulty,
		Expires:    settings.ChallengeTTL,
	}
	if m.store == nil {
		return nil, errors.New("captcha store is unavailable")
	}
	challenge, err := pkgcap.GenerateChallenge(m.secret, challengeConfig, scope)
	if err != nil {
		return nil, err
	}
	// Require an expiring issuance record so losing the nonce store cannot
	// make an old, correctly signed proof redeemable again.
	key := challengeKeyPrefix + pkgcap.JwtSigHex(challenge.Token)
	ttl := max(time.Until(time.UnixMilli(challenge.Expires)), time.Millisecond)
	if err := m.store.Set(ctx, key, "1", ttl); err != nil {
		return nil, err
	}
	return challenge, nil
}

// RedeemResponse is returned to the client on redeem.
type RedeemResponse struct {
	Success bool   `json:"success"`
	Token   string `json:"token,omitempty"`
	Expires int64  `json:"expires,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Redeem verifies PoW solutions and returns a one-time redeem token.
func (m *Manager) Redeem(ctx context.Context, token string, solutions []int, scope string) (*RedeemResponse, error) {
	sigHex := pkgcap.JwtSigHex(token)
	if sigHex == "" {
		return &RedeemResponse{Success: false, Error: "invalid_token"}, nil
	}

	_, err := pkgcap.VerifyChallengeSolutions(token, solutions, m.secret, scope)
	if err != nil {
		return &RedeemResponse{Success: false, Error: err.Error()}, nil //nolint:nilerr // validation errors are returned as response, not system errors
	}

	_, issued, err := sGetAndDelete(ctx, m.store, challengeKeyPrefix+sigHex)
	if err != nil {
		return &RedeemResponse{Success: false, Error: "nonce_store_error"}, err
	}
	if !issued {
		return &RedeemResponse{Success: false, Error: "already_redeemed"}, nil
	}

	settings, err := CurrentSettings(ctx)
	if err != nil {
		return &RedeemResponse{Success: false, Error: "settings_load_error"}, err
	}

	id := pkgcap.RandomHex(redeemTokenIDLength)
	verToken := pkgcap.RandomHex(redeemVerTokenLength)
	verHashBytes := sha256.Sum256([]byte(verToken))
	verHashHex := hex.EncodeToString(verHashBytes[:])

	tokenKey := "cap:token:" + id + ":" + verHashHex
	tokenExpires := time.Now().Add(settings.TokenTTL)
	storeVal := strconv.FormatInt(tokenExpires.UnixNano(), 10) + "|" + scope

	if err := m.store.Set(ctx, tokenKey, storeVal, settings.TokenTTL); err != nil {
		return &RedeemResponse{Success: false, Error: "token_store_error"}, err
	}

	return &RedeemResponse{
		Success: true,
		Token:   id + ":" + verToken,
		Expires: tokenExpires.UnixNano() / int64(time.Millisecond),
	}, nil
}

// VerifyToken validates and consumes the redeem token (single-use).
func (m *Manager) VerifyToken(ctx context.Context, token string, expectedScope string) (bool, error) {
	if token == "" {
		return false, nil
	}
	parts := strings.Split(token, ":")
	if len(parts) != tokenPartsCount {
		return false, nil
	}
	id := parts[0]
	verToken := parts[1]

	verHashBytes := sha256.Sum256([]byte(verToken))
	verHashHex := hex.EncodeToString(verHashBytes[:])

	tokenKey := "cap:token:" + id + ":" + verHashHex

	val, exists, err := sGetAndDelete(ctx, m.store, tokenKey)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, nil
	}

	valParts := strings.Split(val, "|")
	if len(valParts) != valuePartsCount {
		return false, nil
	}

	expNano, err := strconv.ParseInt(valParts[0], 10, 64)
	if err != nil {
		return false, nil //nolint:nilerr // invalid format is treated as validation failure
	}
	tokenScope := valParts[1]

	if expectedScope != "" && tokenScope != expectedScope {
		return false, nil
	}

	if time.Now().UnixNano() > expNano {
		return false, nil
	}

	return true, nil
}

func sGetAndDelete(ctx context.Context, store tokenStore, key string) (string, bool, error) {
	if store == nil {
		return "", false, nil
	}
	return store.GetAndDelete(ctx, key)
}

var (
	defaultManager *Manager
	once           sync.Once
)

// GetDefaultManager yields the global singleton CAPTCHA manager.
func GetDefaultManager() *Manager {
	once.Do(func() {
		var secret []byte
		if config.Config != nil && strings.TrimSpace(config.Config.App.SessionSecret) != "" {
			secret = []byte(config.Config.App.SessionSecret)
		}
		if len(secret) == 0 {
			return
		}

		// Cap state must not roll back with Redis. Old broker-issued tokens
		// intentionally expire rather than being imported into SQL.
		defaultManager = NewManager(secret, store.Tokens{})
	})
	return defaultManager
}
