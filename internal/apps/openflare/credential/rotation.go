// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package credential

import (
	"errors"
	"strings"

	"github.com/Rain-kl/OpenFlare/pkg/util"
)

// MinSessionSecretBytes is the minimum length of a secret used for automation.
const MinSessionSecretBytes = 32

// NewRewrapper returns the operation that re-encrypts stored values with a new session secret.
func NewRewrapper(oldSecret, newSecret string) (func(string) (string, error), error) {
	if len(newSecret) < MinSessionSecretBytes {
		return nil, errors.New("the new session secret must be at least 32 bytes")
	}
	oldKey, newKey := deriveKey(oldSecret), deriveKey(newSecret)
	return func(value string) (string, error) {
		return rewrapCredential(value, oldKey, newKey)
	}, nil
}

func rewrapCredential(stored, oldKey, newKey string) (string, error) {
	ciphertext := strings.TrimPrefix(strings.TrimSpace(stored), Prefix)
	if _, err := util.Decrypt(newKey, ciphertext); err == nil {
		return stored, nil
	}
	if oldKey == "" {
		return "", errors.New("the current configuration has no old session secret")
	}
	plaintext, err := util.Decrypt(oldKey, ciphertext)
	if err != nil {
		return "", errors.New("unable to decrypt with the current or new session secret")
	}
	replacement, err := sealWithKey(newKey, plaintext)
	if err != nil {
		return "", errors.New("unable to encrypt with the new session secret")
	}
	decrypted, err := util.Decrypt(newKey, strings.TrimPrefix(replacement, Prefix))
	if err != nil || decrypted != plaintext {
		return "", errors.New("could not verify the encrypted replacement")
	}
	return replacement, nil
}
