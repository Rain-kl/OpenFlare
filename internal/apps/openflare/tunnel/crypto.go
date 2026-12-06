// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package tunnel implements control-plane management, authentication, routing, and deployment for OpenFlare tunnels.
package tunnel

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	bootstrapTokenPrefix = "oftok1_"
	bootstrapKindTunnel  = "tunnel"

	tunnelIDTokenBytes                  = 12
	tunnelSecretTokenBytes              = 24
	sessionTokenBytes                   = 20
	connectorOfflineHeartbeatMultiplier = 3
	minConnectorOfflineWindow           = 15 * time.Second

	colTunnelStatus           = "status"
	colTunnelAccessToken      = "access_token"
	colTunnelQuarantinedAt    = "quarantined_at"
	colTunnelQuarantineReason = "quarantine_reason"
	colTunnelUpdateRequested  = "update_requested"
)

// BootstrapTokenPayload packs control-plane URL, credential role, and secret token
// into a single opaque string that users can pass directly to openflared --token.
type BootstrapTokenPayload struct {
	Version   int    `json:"v"`
	ServerURL string `json:"s,omitempty"`
	Kind      string `json:"k"`
	Token     string `json:"t"`
}

// GenerateRandomToken creates a cryptographically random hex token with an optional prefix.
func GenerateRandomToken(prefix string, numBytes int) (string, error) {
	if numBytes <= 0 {
		numBytes = 24
	}
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

// EncodeBootstrapToken serializes a self-contained CLI bootstrap token string.
func EncodeBootstrapToken(serverURL, kind, token string) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", errors.New("token cannot be empty")
	}
	payload := BootstrapTokenPayload{
		Version:   1,
		ServerURL: strings.TrimRight(strings.TrimSpace(serverURL), "/"),
		Kind:      strings.TrimSpace(kind),
		Token:     token,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return bootstrapTokenPrefix + base64.RawURLEncoding.EncodeToString(encoded), nil
}

// DecodeBootstrapToken parses an oftok1_* token (or raw base64url JSON) and returns its payload.
func DecodeBootstrapToken(raw string) (*BootstrapTokenPayload, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("token cannot be empty")
	}
	trimmed = strings.TrimPrefix(trimmed, bootstrapTokenPrefix)
	decoded, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, err
	}
	var payload BootstrapTokenPayload
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return nil, err
	}
	if payload.Version != 1 || strings.TrimSpace(payload.Token) == "" {
		return nil, errors.New("invalid bootstrap token payload")
	}
	return &payload, nil
}

// ExtractRawToken extracts the underlying secret token whether caller supplied a raw token or oftok1_ wrapper.
func ExtractRawToken(raw string, expectedKind string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, bootstrapTokenPrefix) {
		if payload, err := DecodeBootstrapToken(trimmed); err == nil {
			if expectedKind == "" || payload.Kind == "" || payload.Kind == expectedKind {
				return strings.TrimSpace(payload.Token)
			}
		}
	}
	return trimmed
}

func constantTimeTokenEqual(expected, supplied string) bool {
	if expected == "" || supplied == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(supplied)) == 1
}
