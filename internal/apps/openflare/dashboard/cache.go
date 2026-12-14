// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package dashboard

import (
	"sync"
	"time"
)

const (
	overviewCacheTTL         = 30 * time.Second
	overviewExtendedCacheTTL = 60 * time.Second
)

type overviewCacheEntry struct {
	payload   *OverviewPayload
	expiresAt time.Time
}

var overviewCache struct {
	mu      sync.Mutex
	entries map[int]overviewCacheEntry
}

func overviewCacheTTLForHours(hours int) time.Duration {
	if hours > defaultDashboardHours {
		return overviewExtendedCacheTTL
	}
	return overviewCacheTTL
}

func getCachedOverview(hours int) (*OverviewPayload, bool) {
	overviewCache.mu.Lock()
	defer overviewCache.mu.Unlock()
	entry, ok := overviewCache.entries[hours]
	if !ok || entry.payload == nil || time.Now().After(entry.expiresAt) {
		return nil, false
	}
	return entry.payload, true
}

func setCachedOverview(hours int, payload *OverviewPayload) {
	overviewCache.mu.Lock()
	defer overviewCache.mu.Unlock()
	if overviewCache.entries == nil {
		overviewCache.entries = make(map[int]overviewCacheEntry)
	}
	overviewCache.entries[hours] = overviewCacheEntry{
		payload:   payload,
		expiresAt: time.Now().Add(overviewCacheTTLForHours(hours)),
	}
}

func clearOverviewCache() {
	overviewCache.mu.Lock()
	defer overviewCache.mu.Unlock()
	overviewCache.entries = nil
}
