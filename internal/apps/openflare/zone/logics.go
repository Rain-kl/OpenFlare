// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package zone manages registered roots and their exact or wildcard hostnames.
package zone

import (
	"context"
	"errors"
	"time"

	cf "github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/orchestrator"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/routeidentity"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

// Input is the mutable Zone payload.
type Input struct {
	Domain string `json:"domain"`
}

// View is a registered root domain returned by the zone API.
type View = cpsite.Zone // @name model.Zone

// DomainView is a domain binding returned by the zone API.
type DomainView = cpsite.ZoneDomain // @name model.ZoneDomain

// DomainInput is the mutable Zone-domain payload.
type DomainInput struct {
	Domain string `json:"domain"`
	CertID *uint  `json:"cert_id"`
}

// Overview joins a Zone with its explicit domains.
type Overview struct {
	Zone    cpsite.Zone         `json:"zone"`
	Domains []cpsite.ZoneDomain `json:"domains"`
}

// CleanupUnlinkedDomainsResult reports how many unlinked domains were deleted from a Zone.
type CleanupUnlinkedDomainsResult struct {
	DeletedCount int64 `json:"deleted_count"`
}

// ListItem is a Zone list row with denormalized domain count for the UI.
type ListItem struct {
	ID          uint      `json:"id"`
	Domain      string    `json:"domain"`
	DomainCount int64     `json:"domain_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func validateZoneRootDomain(raw string) (string, error) {
	domain, err := routeidentity.NormalizeDomain(raw)
	if err != nil {
		return "", badRequestErr(err)
	}
	root, err := routeidentity.ZoneRoot(domain)
	if err != nil || root != domain {
		return "", badRequestErr(ErrInvalidZoneRoot)
	}
	return domain, nil
}

func validateZoneDomainInput(ctx context.Context, zoneDomain, rawDomain string, certID *uint) (string, error) {
	domain, err := routeidentity.NormalizeDomain(rawDomain)
	if err != nil {
		return "", badRequestErr(err)
	}
	root, err := routeidentity.ZoneRoot(domain)
	if err != nil || root != zoneDomain {
		return "", badRequestErr(ErrDomainOutsideZone)
	}
	if certID != nil {
		if _, err := cpcert.GetCertificateByID(ctx, *certID); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return "", notFoundErr(ErrCertificateNotFound)
			}
			return "", err
		}
	}
	return domain, nil
}

// Create persists a validated registered root.
func Create(ctx context.Context, input Input) (*View, error) {
	domain, err := validateZoneRootDomain(input.Domain)
	if err != nil {
		return nil, err
	}
	zone := &cpsite.Zone{Domain: domain}
	if err := cpsite.CreateZone(ctx, zone); err != nil {
		if db.IsUniqueConstraintError(err) {
			return nil, conflictErr(ErrDomainExists)
		}
		return nil, err
	}
	return zone, nil
}

// Update replaces a Zone's mutable fields.
func Update(ctx context.Context, id uint, input Input) (*View, error) {
	zone, err := cpsite.GetZoneByID(ctx, id)
	if err != nil {
		return nil, err
	}
	domain, err := validateZoneRootDomain(input.Domain)
	if err != nil {
		return nil, err
	}
	zone.Domain = domain
	if err := cpsite.SaveZone(ctx, zone); err != nil {
		if db.IsUniqueConstraintError(err) {
			return nil, conflictErr(ErrDomainExists)
		}
		return nil, err
	}
	return zone, nil
}

// List returns all Zones in stable domain order, with domain counts for list cards.
func List(ctx context.Context) ([]ListItem, error) {
	zones, err := cpsite.ListZones(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := cpsite.ListZoneDomainCounts(ctx)
	if err != nil {
		return nil, err
	}
	counts := make(map[uint]int64, len(rows))
	for _, row := range rows {
		counts[row.ZoneID] = row.Count
	}

	items := make([]ListItem, 0, len(zones))
	for _, zone := range zones {
		items = append(items, ListItem{
			ID:          zone.ID,
			Domain:      zone.Domain,
			DomainCount: counts[zone.ID],
			CreatedAt:   zone.CreatedAt,
			UpdatedAt:   zone.UpdatedAt,
		})
	}
	return items, nil
}

// GetOverview returns a Zone and its domains.
func GetOverview(ctx context.Context, id uint) (*Overview, error) {
	zone, err := cpsite.GetZoneByID(ctx, id)
	if err != nil {
		return nil, err
	}
	domains, err := cpsite.ListZoneDomainsByZoneID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &Overview{Zone: *zone, Domains: domains}, nil
}

// CreateDomain adds a validated exact or wildcard hostname to a Zone.
func CreateDomain(ctx context.Context, zoneID uint, input DomainInput) (*DomainView, error) {
	zone, err := cpsite.GetZoneByID(ctx, zoneID)
	if err != nil {
		return nil, err
	}
	domain, err := validateZoneDomainInput(ctx, zone.Domain, input.Domain, input.CertID)
	if err != nil {
		return nil, err
	}
	item := &cpsite.ZoneDomain{ZoneID: zoneID, Domain: domain, CertID: input.CertID}
	if err := cpsite.CreateZoneDomain(ctx, item); err != nil {
		if db.IsUniqueConstraintError(err) {
			return nil, conflictErr(ErrDomainExists)
		}
		return nil, err
	}
	return item, nil
}

// UpdateDomain replaces a Zone-domain's mutable fields.
func UpdateDomain(ctx context.Context, zoneID, id uint, input DomainInput) (*DomainView, error) {
	item, err := cpsite.GetZoneDomainByZoneAndID(ctx, zoneID, id)
	if err != nil {
		return nil, err
	}
	zone, err := cpsite.GetZoneByID(ctx, zoneID)
	if err != nil {
		return nil, err
	}
	domain, err := validateZoneDomainInput(ctx, zone.Domain, input.Domain, input.CertID)
	if err != nil {
		return nil, err
	}
	item.Domain, item.CertID = domain, input.CertID
	if err = cpsite.SaveZoneDomain(ctx, item); err != nil {
		if db.IsUniqueConstraintError(err) {
			return nil, conflictErr(ErrDomainExists)
		}
		return nil, err
	}
	return item, nil
}

func deleteUnboundDomain(ctx context.Context, item *cpsite.ZoneDomain, memberID uint) (bool, error) {
	if memberID != 0 {
		if delErr := cf.DeleteManagedRecord(ctx, memberID); delErr != nil {
			logger.WarnF(ctx, "[Zone] delete managed Cloudflare record failed for domain %s (member_id=%d): %v", item.Domain, memberID, delErr)
		}
	}
	deleted, err := orchestrator.DeleteUnlinkedDomain(ctx, item.ZoneID, item.ID)
	if err != nil {
		logger.ErrorF(ctx, "[Zone] delete unlinked domain failed: zone_id=%d domain_id=%d error=%v", item.ZoneID, item.ID, err)
		return false, err
	}
	return deleted, nil
}

// DeleteDomain removes a Zone domain that is not bound to a proxy route.
func DeleteDomain(ctx context.Context, zoneID, id uint) error {
	item, err := cpsite.GetZoneDomainByZoneAndID(ctx, zoneID, id)
	if err != nil {
		return err
	}
	if item.ProxyRouteID != nil {
		return conflictErr(errDomainBound)
	}
	memberIDs, err := pointing.DomainBindingIDs(ctx, []uint{item.ID})
	if err != nil {
		return err
	}
	deleted, err := deleteUnboundDomain(ctx, item, memberIDs[item.ID])
	if err != nil {
		return err
	}
	if !deleted {
		return conflictErr(errDomainBound)
	}
	return nil
}

// CleanupUnlinkedDomains deletes every domain in a Zone that is not bound to a proxy route.
func CleanupUnlinkedDomains(ctx context.Context, zoneID uint) (*CleanupUnlinkedDomainsResult, error) {
	if _, err := cpsite.GetZoneByID(ctx, zoneID); err != nil {
		return nil, err
	}
	domains, err := cpsite.ListUnlinkedZoneDomainsByZoneID(ctx, zoneID)
	if err != nil {
		return nil, err
	}
	domainIDs := make([]uint, len(domains))
	for i := range domains {
		domainIDs[i] = domains[i].ID
	}
	memberIDs, err := pointing.DomainBindingIDs(ctx, domainIDs)
	if err != nil {
		return nil, err
	}
	var deletedCount int64
	for i := range domains {
		deleted, delErr := deleteUnboundDomain(ctx, &domains[i], memberIDs[domains[i].ID])
		if delErr != nil {
			return nil, delErr
		}
		if deleted {
			deletedCount++
		}
	}
	return &CleanupUnlinkedDomainsResult{DeletedCount: deletedCount}, nil
}

// Delete removes a Zone that has no remaining domains.
func Delete(ctx context.Context, id uint) error {
	if _, err := cpsite.GetZoneByID(ctx, id); err != nil {
		return err
	}
	count, err := cpsite.CountZoneDomainsByZoneID(ctx, id)
	if err != nil {
		return err
	}
	if count > 0 {
		return conflictErr(errZoneHasDomainsErr)
	}
	return cpsite.DeleteZone(ctx, id)
}
