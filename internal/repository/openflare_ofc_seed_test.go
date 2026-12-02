// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

func TestOFCArchiveSeedLease(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previous := db.Redis
	db.Redis = client
	t.Cleanup(func() {
		db.Redis = previous
		require.NoError(t, client.Close())
	})

	const lifetime = time.Minute
	results := make(chan bool, 8)
	var contenders errgroup.Group
	for range cap(results) {
		contenders.Go(func() error {
			won, err := ClaimOFCArchiveSeed(context.Background(), "us", 11, lifetime)
			results <- won
			return err
		})
	}
	require.NoError(t, contenders.Wait())
	close(results)
	winners := 0
	for won := range results {
		if won {
			winners++
		}
	}
	require.Equal(t, 1, winners)

	claim := func(group string, deployment uint) bool {
		won, err := ClaimOFCArchiveSeed(t.Context(), group, deployment, lifetime)
		require.NoError(t, err)
		return won
	}
	require.False(t, claim("us", 11))
	require.True(t, claim("jp", 11))
	require.True(t, claim("us", 12))
	server.FastForward(lifetime)
	require.True(t, claim("us", 11))
}
