// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import (
	"context"
	"testing"
	"time"
)

func TestRedisJSONNilGuards(t *testing.T) {
	prev := Redis
	Redis = nil
	t.Cleanup(func() { Redis = prev })

	ctx := context.Background()
	var dst map[string]string

	if err := HSetJSON(ctx, "h", "k", "v"); err == nil {
		t.Fatal("HSetJSON(nil Redis) = nil, want error")
	}
	if err := HGetJSON(ctx, "h", "k", &dst); err == nil {
		t.Fatal("HGetJSON(nil Redis) = nil, want error")
	}
	if err := SetJSON(ctx, "k", "v", time.Minute); err == nil {
		t.Fatal("SetJSON(nil Redis) = nil, want error")
	}
	if err := GetJSON(ctx, "k", &dst); err == nil {
		t.Fatal("GetJSON(nil Redis) = nil, want error")
	}
	if err := PublishInvalidation(ctx, "ch", "reset"); err != nil {
		t.Fatalf("PublishInvalidation(nil Redis) error = %v, want nil", err)
	}
}
