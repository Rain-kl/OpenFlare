// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

// WSMessageTypeCachePurge delivers an active HTTP cache purge command to edge nodes.
const WSMessageTypeCachePurge = "cache_purge"

// WSMessageTypeCachePurgeResult reports an edge node's purge execution outcome.
const WSMessageTypeCachePurgeResult = "cache_purge_result"

const (
	// CachePurgeModeSite purges all cached entries for the specified route.
	CachePurgeModeSite = "site"
	// CachePurgeModePrefix purges cached entries whose request path matches the target prefix.
	CachePurgeModePrefix = "prefix"
	// CachePurgeModeURL purges cached entries whose request target matches the exact target.
	CachePurgeModeURL = "url"
)

// CachePurgeCommand instructs edge nodes to evict cached entries and fence in-flight fills.
type CachePurgeCommand struct {
	Host       string `json:"host,omitempty"`
	Generation uint64 `json:"generation"`
	PathOnly   bool   `json:"path_only,omitempty"`
	RouteID    uint64 `json:"route_id"`
	Mode       string `json:"mode"`
	Target     string `json:"target,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
}
