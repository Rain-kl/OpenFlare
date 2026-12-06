// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package util

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"testing"
)

func TestEncryptDecryptRoundTripAndErrors(t *testing.T) {
	key := hex.EncodeToString(make([]byte, aesKeyLength))

	sealed, err := Encrypt(key, "sensitive-token")
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}
	opened, err := Decrypt(key, sealed)
	if err != nil {
		t.Fatalf("Decrypt() error = %v", err)
	}
	if opened != "sensitive-token" {
		t.Fatalf("Decrypt() = %q, want %q", opened, "sensitive-token")
	}

	if _, err := Encrypt("not-hex", "x"); err == nil {
		t.Fatal("expected invalid hex error")
	}
	if _, err := Encrypt("abcd", "x"); err == nil {
		t.Fatal("expected short key error")
	}
	if _, err := Decrypt(key, Base64Encode([]byte("short"))); err == nil {
		t.Fatal("expected short ciphertext error")
	}
	wrongKey := hex.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	if _, err := Decrypt(wrongKey, sealed); err == nil {
		t.Fatal("expected decrypt failure with wrong key")
	}
}

func TestEd25519Verify(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	msg := []byte("payload")
	sig := ed25519.Sign(priv, msg)

	if !Ed25519Verify(pub, msg, sig) {
		t.Fatal("expected valid signature to verify")
	}
	if Ed25519Verify(pub, []byte("tampered"), sig) {
		t.Fatal("expected tampered message to fail")
	}
	if Ed25519Verify([]byte("short"), msg, sig) || Ed25519Verify(pub, msg, []byte("short")) {
		t.Fatal("expected malformed key/sig lengths to return false")
	}
}
