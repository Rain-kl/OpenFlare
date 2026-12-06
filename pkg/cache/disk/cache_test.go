// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package disk

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestDiskCacheBasic(t *testing.T) {
	c := New(t.TempDir())
	defer func() { _ = c.Clear() }()

	key := "key1"
	val := []byte("value1")

	if _, err := c.Get(key); err != ErrCacheMiss {
		t.Fatalf("expected ErrCacheMiss, got %v", err)
	}

	if err := c.Set(key, val, 10*time.Second); err != nil {
		t.Fatalf("failed to set cache: %v", err)
	}

	got, err := c.Get(key)
	if err != nil {
		t.Fatalf("failed to get cache: %v", err)
	}
	if !bytes.Equal(got, val) {
		t.Errorf("expected %s, got %s", val, got)
	}

	if err := c.Delete(key); err != nil {
		t.Fatalf("failed to delete: %v", err)
	}
	if _, err := c.Get(key); err != ErrCacheMiss {
		t.Errorf("expected ErrCacheMiss after delete, got %v", err)
	}
}

func TestDiskCacheTTL(t *testing.T) {
	c := New(t.TempDir())
	now := time.Now()
	c.now = func() time.Time { return now }
	defer func() { _ = c.Clear() }()

	key := "ttlkey"
	val := []byte("ttlval")

	if err := c.Set(key, val, 60*time.Millisecond); err != nil {
		t.Fatalf("failed to set: %v", err)
	}

	got, err := c.Get(key)
	if err != nil {
		t.Fatalf("failed to get: %v", err)
	}
	if !bytes.Equal(got, val) {
		t.Errorf("expected %s, got %s", val, got)
	}

	now = now.Add(90 * time.Millisecond)

	if _, err := c.Get(key); err != ErrCacheMiss {
		t.Errorf("expected ErrCacheMiss after TTL expiration, got %v", err)
	}
}

func TestDiskCacheExpirationPolicies(t *testing.T) {
	c := New(t.TempDir())
	now := time.Now()
	c.now = func() time.Time { return now }
	defer func() { _ = c.Clear() }()
	c.defaultTTL = 40 * time.Millisecond

	if err := c.Set("default", []byte("default"), DefaultExpiration); err != nil {
		t.Fatalf("Set(default, DefaultExpiration) returned error: %v", err)
	}
	if err := c.Set("custom", []byte("custom"), 90*time.Millisecond); err != nil {
		t.Fatalf("Set(custom, 90ms) returned error: %v", err)
	}
	if err := c.Set("permanent", []byte("permanent"), NoExpiration); err != nil {
		t.Fatalf("Set(permanent, NoExpiration) returned error: %v", err)
	}

	now = now.Add(60 * time.Millisecond)

	if _, err := c.Get("default"); err != ErrCacheMiss {
		t.Errorf("Get(default) error = %v, want ErrCacheMiss", err)
	}
	if _, err := c.Get("custom"); err != nil {
		t.Errorf("Get(custom) returned error before custom TTL elapsed: %v", err)
	}
	if _, err := c.Get("permanent"); err != nil {
		t.Errorf("Get(permanent) returned error: %v", err)
	}

	now = now.Add(50 * time.Millisecond)

	if _, err := c.Get("custom"); err != ErrCacheMiss {
		t.Errorf("Get(custom) error = %v, want ErrCacheMiss", err)
	}
	if _, err := c.Get("permanent"); err != nil {
		t.Errorf("Get(permanent) returned error after other entries expired: %v", err)
	}
}

func TestDiskCacheNoExpirationSurvivesReload(t *testing.T) {
	testDir := t.TempDir()

	c := New(testDir)
	if err := c.Set("permanent", []byte("value"), NoExpiration); err != nil {
		t.Fatalf("Set(permanent, NoExpiration) returned error: %v", err)
	}

	reloaded := New(testDir)
	defer func() { _ = reloaded.Clear() }()

	got, err := reloaded.Get("permanent")
	if err != nil {
		t.Fatalf("reloaded Get(permanent) returned error: %v", err)
	}
	if !bytes.Equal(got, []byte("value")) {
		t.Errorf("reloaded Get(permanent) = %q, want %q", got, "value")
	}
}

func TestDiskCacheLRUEviction(t *testing.T) {
	c := New(t.TempDir())
	defer func() { _ = c.Clear() }()

	// 8 bytes header + 2 bytes payload = 10 bytes per entry; max 20 bytes holds 2 entries.
	c.maxSize = 20
	c.lruEnabled = true

	if err := c.Set("k1", []byte("v1"), DefaultExpiration); err != nil {
		t.Fatalf("failed to set k1: %v", err)
	}
	if err := c.Set("k2", []byte("v2"), DefaultExpiration); err != nil {
		t.Fatalf("failed to set k2: %v", err)
	}

	if _, err := c.Get("k1"); err != nil {
		t.Errorf("k1 should exist: %v", err)
	}
	if _, err := c.Get("k2"); err != nil {
		t.Errorf("k2 should exist: %v", err)
	}

	_, _ = c.Get("k1") // k1 is now MRU, k2 is LRU

	if err := c.Set("k3", []byte("v3"), DefaultExpiration); err != nil {
		t.Fatalf("failed to set k3: %v", err)
	}

	if _, err := c.Get("k2"); err != ErrCacheMiss {
		t.Errorf("expected k2 to be evicted, got error %v", err)
	}
	if _, err := c.Get("k1"); err != nil {
		t.Errorf("k1 should still exist: %v", err)
	}
	if _, err := c.Get("k3"); err != nil {
		t.Errorf("k3 should exist: %v", err)
	}
}

func TestDiskCacheCleanupWorkerStops(t *testing.T) {
	c := New(t.TempDir())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.StartCleanupWorkerWithContext(context.Background(), 10*time.Millisecond)
	}()

	c.StopCleanupWorker()
	c.StopCleanupWorker() // idempotent

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cleanup worker did not exit after StopCleanupWorker")
	}
}
