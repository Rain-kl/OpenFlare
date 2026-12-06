// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package site

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/site/internal/store"
)

// Zone describes data owned by the site module.
type Zone = store.Zone // @name model.Zone

// ZoneDomain describes data owned by the site module.
type ZoneDomain = store.ZoneDomain // @name model.ZoneDomain

// ZoneDomainCount describes data owned by the site module.
type ZoneDomainCount = store.ZoneDomainCount

// ListZones returns all zones ordered by domain ascending.
func ListZones(ctx context.Context) ([]Zone, error) {
	return store.ListZones(ctx)
}

// GetZoneByID returns a zone by primary key.
func GetZoneByID(ctx context.Context, id uint) (*Zone, error) {
	return store.GetZoneByID(ctx, id)
}

// CreateZone creates a zone record.
func CreateZone(ctx context.Context, zone *Zone) error {
	return store.CreateZone(ctx, zone)
}

// SaveZone persists zone updates.
func SaveZone(ctx context.Context, zone *Zone) error {
	return store.SaveZone(ctx, zone)
}

// DeleteZone deletes a zone by primary key.
func DeleteZone(ctx context.Context, id uint) error {
	return store.DeleteZone(ctx, id)
}

// ListZoneDomainCounts returns per-zone domain counts for list cards.
func ListZoneDomainCounts(ctx context.Context) ([]ZoneDomainCount, error) {
	return store.ListZoneDomainCounts(ctx)
}

// ListZoneDomainsByZoneID returns domains under a zone ordered by domain ascending.
func ListZoneDomainsByZoneID(ctx context.Context, zoneID uint) ([]ZoneDomain, error) {
	return store.ListZoneDomainsByZoneID(ctx, zoneID)
}

// ListUnlinkedZoneDomainsByZoneID returns domains under a zone not bound to any proxy route.
func ListUnlinkedZoneDomainsByZoneID(ctx context.Context, zoneID uint) ([]ZoneDomain, error) {
	return store.ListUnlinkedZoneDomainsByZoneID(ctx, zoneID)
}

// CountZoneDomainsByZoneID counts domains under a zone.
func CountZoneDomainsByZoneID(ctx context.Context, zoneID uint) (int64, error) {
	return store.CountZoneDomainsByZoneID(ctx, zoneID)
}

// GetZoneDomainByID returns a ZoneDomain by primary key.
func GetZoneDomainByID(ctx context.Context, id uint) (*ZoneDomain, error) {
	return store.GetZoneDomainByID(ctx, id)
}

// GetZoneDomainByZoneAndID returns a domain scoped to a zone.
func GetZoneDomainByZoneAndID(ctx context.Context, zoneID, id uint) (*ZoneDomain, error) {
	return store.GetZoneDomainByZoneAndID(ctx, zoneID, id)
}

// CreateZoneDomain creates a zone domain record.
func CreateZoneDomain(ctx context.Context, domain *ZoneDomain) error {
	return store.CreateZoneDomain(ctx, domain)
}

// SaveZoneDomain persists zone domain updates.
func SaveZoneDomain(ctx context.Context, domain *ZoneDomain) error {
	return store.SaveZoneDomain(ctx, domain)
}

// ListZoneDomainsByRouteID returns the domains bound to a proxy route.
func ListZoneDomainsByRouteID(ctx context.Context, routeID uint) ([]ZoneDomain, error) {
	return store.ListZoneDomainsByRouteID(ctx, routeID)
}

// ListZoneDomainsByIDs returns explicit domains in the requested ID order.
func ListZoneDomainsByIDs(ctx context.Context, domainIDs []uint) ([]ZoneDomain, error) {
	return store.ListZoneDomainsByIDs(ctx, domainIDs)
}

// CountZoneDomainsByCertificateID counts zone domains referencing certificateID.
func CountZoneDomainsByCertificateID(ctx context.Context, certificateID uint) (int64, error) {
	return store.CountZoneDomainsByCertificateID(ctx, certificateID)
}

// CountZoneDomainsByIDs counts how many of domainIDs currently exist.
func CountZoneDomainsByIDs(ctx context.Context, domainIDs []uint) (int64, error) {
	return store.CountZoneDomainsByIDs(ctx, domainIDs)
}

// ListZoneDomains returns zone domains ordered by domain.
func ListZoneDomains(ctx context.Context) ([]ZoneDomain, error) {
	return store.ListZoneDomains(ctx)
}
