// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cap

import (
	"context"
	"testing"
	"time"
)

func TestGenerateSolveAndVerifyChallenge(t *testing.T) {
	secret := []byte("cap-test-secret")
	ch, err := GenerateChallenge(secret, ChallengeConfig{
		Count:      3,
		Size:       16,
		Difficulty: 3,
		Expires:    time.Minute,
	}, "login")
	if err != nil {
		t.Fatalf("GenerateChallenge() error = %v", err)
	}

	solutions := Solve(ch.Token, ch.Challenge.C, ch.Challenge.S, ch.Challenge.D)
	payload, err := VerifyChallengeSolutions(ch.Token, solutions, secret, "login")
	if err != nil {
		t.Fatalf("VerifyChallengeSolutions() error = %v", err)
	}
	if payload.Scope != "login" || payload.Count != 3 {
		t.Fatalf("unexpected payload: %+v", payload)
	}

	if _, err := VerifyChallengeSolutions(ch.Token, solutions, secret, "register"); err == nil {
		t.Fatal("expected scope mismatch error")
	}
	if _, err := VerifyChallengeSolutions(ch.Token, solutions[:1], secret, "login"); err == nil {
		t.Fatal("expected invalid solution count error")
	}
	wrong := append([]int(nil), solutions...)
	wrong[0] = -999999
	if _, err := VerifyChallengeSolutions(ch.Token, wrong, secret, "login"); err == nil {
		t.Fatal("expected invalid solution error")
	}
}

func TestMemoryStoreAtomicOpsAndClose(t *testing.T) {
	store := NewMemoryStore(10 * time.Millisecond)
	defer store.Close()

	ctx := context.Background()
	won, err := store.SetNX(ctx, "k", "v1", time.Minute)
	if err != nil || !won {
		t.Fatalf("first SetNX = (%v, %v), want (true, nil)", won, err)
	}
	wonAgain, err := store.SetNX(ctx, "k", "v2", time.Minute)
	if err != nil || wonAgain {
		t.Fatalf("second SetNX = (%v, %v), want (false, nil)", wonAgain, err)
	}

	val, ok, err := store.GetAndDelete(ctx, "k")
	if err != nil || !ok || val != "v1" {
		t.Fatalf("GetAndDelete = (%q, %v, %v), want (\"v1\", true, nil)", val, ok, err)
	}
	if _, ok, err := store.Get(ctx, "k"); err != nil || ok {
		t.Fatalf("Get after GetAndDelete = (%v, %v), want (false, nil)", ok, err)
	}

	store.Close()
}
