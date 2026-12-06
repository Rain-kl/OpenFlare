// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package site

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/site/internal/store"
)

// Origin describes data owned by the site module.
type Origin = store.Origin

// OriginProxyRoute describes data owned by the site module.
type OriginProxyRoute = store.OriginProxyRoute

// OriginRouteCount describes data owned by the site module.
type OriginRouteCount = store.OriginRouteCount

// ListOrigins lists all origin definitions newest first.
func ListOrigins(ctx context.Context) ([]Origin, error) {
	return store.ListOrigins(ctx)
}

// GetOriginByID returns one origin by primary key.
func GetOriginByID(ctx context.Context, id uint) (*Origin, error) {
	return store.GetOriginByID(ctx, id)
}

// GetOriginByAddress returns one origin matching a normalized address.
func GetOriginByAddress(ctx context.Context, address string) (*Origin, error) {
	return store.GetOriginByAddress(ctx, address)
}

// CreateOriginRecord inserts a new origin record.
func CreateOriginRecord(ctx context.Context, origin *Origin) error {
	return store.CreateOriginRecord(ctx, origin)
}

// SaveOrigin persists updates to an existing origin record.
func SaveOrigin(ctx context.Context, origin *Origin) error {
	return store.SaveOrigin(ctx, origin)
}

// DeleteOriginRecord deletes an origin by primary key.
func DeleteOriginRecord(ctx context.Context, id uint) error {
	return store.DeleteOriginRecord(ctx, id)
}

// ListOriginRouteCounts returns proxy-route counts grouped by origin ID.
func ListOriginRouteCounts(ctx context.Context) ([]OriginRouteCount, error) {
	return store.ListOriginRouteCounts(ctx)
}

// ListProxyRoutesByOriginID lists proxy routes associated with originID newest first.
func ListProxyRoutesByOriginID(ctx context.Context, originID uint) ([]OriginProxyRoute, error) {
	return store.ListProxyRoutesByOriginID(ctx, originID)
}

// ListProxyRoutesByOriginIDAsc lists proxy routes associated with originID ordered oldest first.
func ListProxyRoutesByOriginIDAsc(ctx context.Context, originID uint) ([]OriginProxyRoute, error) {
	return store.ListProxyRoutesByOriginIDAsc(ctx, originID)
}

// UpdateProxyRouteOriginAddress rewrites origin_url and upstreams JSON for one proxy route.
func UpdateProxyRouteOriginAddress(ctx context.Context, routeID uint, originURL, upstreamsJSON string) error {
	return store.UpdateProxyRouteOriginAddress(ctx, routeID, originURL, upstreamsJSON)
}

// CountProxyRoutesByOriginID counts proxy routes referencing originID.
func CountProxyRoutesByOriginID(ctx context.Context, originID uint) (int64, error) {
	return store.CountProxyRoutesByOriginID(ctx, originID)
}
