// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
)

const (
	nodeTokenBytes       = 16
	registrationKeyBytes = 32
)

// ErrInvalidRegistrationKey indicates a malformed discovery retry key.
var ErrInvalidRegistrationKey = errors.New("invalid node registration key")

// NewAccessToken generates a credential for a node or discovery issuer.
func NewAccessToken() (string, error) {
	var key [nodeTokenBytes]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(key[:]), nil
}

// NewServerNodeID generates a public identifier for a newly reserved node.
func NewServerNodeID() (string, error) {
	token, err := NewAccessToken()
	if err != nil {
		return "", err
	}
	return "node-" + token, nil
}

// DeriveDiscoveryCredentials derives the stable identity and token for discovery retries.
func DeriveDiscoveryCredentials(key string) (string, string, error) {
	decoded, err := hex.DecodeString(key)
	if err != nil || len(decoded) != registrationKeyBytes {
		return "", "", ErrInvalidRegistrationKey
	}
	nodeHash := sha256.Sum256(append([]byte("openflare:discovery:node:v1:"), decoded...))
	tokenHash := sha256.Sum256(append([]byte("openflare:discovery:token:v1:"), decoded...))
	return "node-" + base64.RawURLEncoding.EncodeToString(nodeHash[:]), hex.EncodeToString(tokenHash[:]), nil
}
