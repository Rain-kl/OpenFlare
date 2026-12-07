// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	pkgcap "github.com/Rain-kl/OpenFlare/pkg/cap"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

func installTestManagerSettings(t *testing.T) func() {
	t.Helper()
	return InstallTestRuntimeSettings(RuntimeSettings{
		ChallengeCount:      3,
		ChallengeSize:       32,
		ChallengeDifficulty: 3,
		ChallengeTTL:        5 * time.Second,
		TokenTTL:            10 * time.Second,
	})
}

func TestCapFullFlow(t *testing.T) {
	cleanup := installTestManagerSettings(t)
	defer cleanup()

	secret := []byte("a-very-long-secret-key-at-least-16-bytes")
	store := pkgcap.NewMemoryStore(1 * time.Minute)
	manager := NewManager(secret, store)

	scope := "test-scope"
	ctx := context.Background()
	resp, err := manager.Generate(ctx, scope)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	if resp.Challenge.C != 3 {
		t.Fatalf("Generate().Challenge.C = %d, want %d", resp.Challenge.C, 3)
	}

	solutions := pkgcap.Solve(resp.Token, resp.Challenge.C, resp.Challenge.S, resp.Challenge.D)

	redeemResp, err := manager.Redeem(ctx, resp.Token, solutions, scope)
	if err != nil {
		t.Fatalf("Redeem() error = %v", err)
	}
	if !redeemResp.Success {
		t.Fatalf("Redeem().Success = false, error = %s", redeemResp.Error)
	}
	if redeemResp.Token == "" {
		t.Fatal("Redeem().Token is empty")
	}

	valid, err := manager.VerifyToken(ctx, redeemResp.Token, scope)
	if err != nil {
		t.Fatalf("VerifyToken() error = %v", err)
	}
	if !valid {
		t.Fatal("VerifyToken() = false, want true")
	}

	validAgain, err := manager.VerifyToken(ctx, redeemResp.Token, scope)
	if err != nil {
		t.Fatalf("VerifyToken() second call error = %v", err)
	}
	if validAgain {
		t.Fatal("VerifyToken() second call = true, want false")
	}
}

func TestRedeemConcurrentRace(t *testing.T) {
	const goroutines = 50

	cleanup := installTestManagerSettings(t)
	defer cleanup()

	secret := []byte("race-test-secret-key-at-least-16-bytes")
	store := pkgcap.NewMemoryStore(1 * time.Minute)
	manager := NewManager(secret, store)

	ctx := context.Background()
	resp, err := manager.Generate(ctx, "login")
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	solutions := pkgcap.Solve(resp.Token, resp.Challenge.C, resp.Challenge.S, resp.Challenge.D)

	var (
		wg      sync.WaitGroup
		success atomic.Int32
		barrier = make(chan struct{})
	)

	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			r, _ := manager.Redeem(ctx, resp.Token, solutions, "login")
			if r != nil && r.Success {
				success.Add(1)
			}
		}()
	}
	close(barrier)
	wg.Wait()

	if got := success.Load(); got != 1 {
		t.Fatalf("successful Redeem count = %d, want %d", got, 1)
	}
}

func TestVerifyTokenConcurrentRace(t *testing.T) {
	const goroutines = 50

	cleanup := installTestManagerSettings(t)
	defer cleanup()

	secret := []byte("race-test-secret-key-at-least-16-bytes")
	store := pkgcap.NewMemoryStore(1 * time.Minute)
	manager := NewManager(secret, store)

	ctx := context.Background()
	resp, err := manager.Generate(ctx, "login")
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	solutions := pkgcap.Solve(resp.Token, resp.Challenge.C, resp.Challenge.S, resp.Challenge.D)
	redeemResp, err := manager.Redeem(ctx, resp.Token, solutions, "login")
	if err != nil || !redeemResp.Success {
		t.Fatalf("Redeem() error = %v, resp = %+v", err, redeemResp)
	}

	var (
		wg      sync.WaitGroup
		success atomic.Int32
		barrier = make(chan struct{})
	)

	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			ok, _ := manager.VerifyToken(ctx, redeemResp.Token, "login")
			if ok {
				success.Add(1)
			}
		}()
	}
	close(barrier)
	wg.Wait()

	if got := success.Load(); got != 1 {
		t.Fatalf("successful VerifyToken count = %d, want %d", got, 1)
	}
}

func TestChallengeCannotBeRedeemedAfterStoreReset(t *testing.T) {
	defer installTestManagerSettings(t)()
	ctx := context.Background()
	broker := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: broker.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	manager := NewManager([]byte("fixture-secret-at-least-sixteen-bytes"), pkgcap.NewRedisStore(client))

	challenge, err := manager.Generate(ctx, "login")
	if err != nil {
		t.Fatal(err)
	}
	solutions := pkgcap.Solve(challenge.Token, challenge.Challenge.C, challenge.Challenge.S, challenge.Challenge.D)
	first, err := manager.Redeem(ctx, challenge.Token, solutions, "login")
	if err != nil || !first.Success {
		t.Fatalf("initial redemption = %+v, %v", first, err)
	}
	broker.FlushAll()
	replay, err := manager.Redeem(ctx, challenge.Token, solutions, "login")
	if err != nil || replay.Success {
		t.Fatalf("redemption after broker reset = %+v, %v; want rejected proof", replay, err)
	}
	fresh, err := manager.Generate(ctx, "login")
	if err != nil {
		t.Fatal(err)
	}
	freshSolutions := pkgcap.Solve(fresh.Token, fresh.Challenge.C, fresh.Challenge.S, fresh.Challenge.D)
	redeemed, err := manager.Redeem(ctx, fresh.Token, freshSolutions, "login")
	if err != nil || !redeemed.Success {
		t.Fatalf("new challenge after reset = %+v, %v; want success", redeemed, err)
	}
}

type failingIssuanceStore struct {
	pkgcap.Store
}

func (failingIssuanceStore) Set(context.Context, string, string, time.Duration) error {
	return errors.New("fixture issuance store unavailable")
}

func TestGenerateFailsWhenIssuanceCannotBeStored(t *testing.T) {
	defer installTestManagerSettings(t)()
	store := pkgcap.NewMemoryStore(0)
	defer store.Close()
	manager := NewManager([]byte("fixture-secret-at-least-sixteen-bytes"), failingIssuanceStore{Store: store})
	challenge, err := manager.Generate(context.Background(), "login")
	if err == nil || challenge != nil {
		t.Fatalf("Generate = %+v, %v; want failure without challenge", challenge, err)
	}
}

func TestDefaultManagerRejectsRestoredBrokerState(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, _ *gorm.DB) {
		defer installTestManagerSettings(t)()
		ctx := context.Background()
		broker := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: broker.Addr()})
		defer client.Close()
		previousRedis, enabled, secret := db.Redis, config.Config.Redis.Enabled, config.Config.App.SessionSecret
		db.Redis = client
		config.Config.Redis.Enabled = true
		config.Config.App.SessionSecret = "disposable-recovery-fixture-secret"
		reset := func() { once = sync.Once{}; defaultManager = nil }
		reset()
		t.Cleanup(func() {
			reset()
			db.Redis = previousRedis
			config.Config.Redis.Enabled = enabled
			config.Config.App.SessionSecret = secret
		})
		manager := GetDefaultManager()
		challenge, err := manager.Generate(ctx, "recovery-fixture")
		if err != nil {
			t.Fatal(err)
		}
		proof := pkgcap.Solve(challenge.Token, challenge.Challenge.C, challenge.Challenge.S, challenge.Challenge.D)
		redeemed, err := manager.Redeem(ctx, challenge.Token, proof, "recovery-fixture")
		if err != nil || !redeemed.Success {
			t.Fatal("initial redemption failed")
		}
		// Restore the exact issuance marker that the legacy Redis store wrote.
		if err := client.Set(ctx, challengeKeyPrefix+pkgcap.JwtSigHex(challenge.Token), "1", 5*time.Second).Err(); err != nil {
			t.Fatal(err)
		}
		reset()
		manager = GetDefaultManager()
		replay, err := manager.Redeem(ctx, challenge.Token, proof, "recovery-fixture")
		if err != nil {
			t.Fatal(err)
		}
		if replay.Success {
			t.Fatal("restored Redis issuance revived a consumed challenge")
		}

		parts := strings.Split(redeemed.Token, ":")
		verificationHash := sha256.Sum256([]byte(parts[1]))
		tokenKey := "cap:token:" + parts[0] + ":" + hex.EncodeToString(verificationHash[:])
		ok, err := manager.VerifyToken(ctx, redeemed.Token, "recovery-fixture")
		if err != nil || !ok {
			t.Fatal("initial token consumption failed")
		}
		staleValue := strconv.FormatInt(redeemed.Expires*int64(time.Millisecond), 10) + "|recovery-fixture"
		if err := client.Set(ctx, tokenKey, staleValue, 10*time.Second).Err(); err != nil {
			t.Fatal(err)
		}
		reset()
		ok, err = GetDefaultManager().VerifyToken(ctx, redeemed.Token, "recovery-fixture")
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			t.Fatal("restored Redis state revived a consumed verification token")
		}
	})
}
