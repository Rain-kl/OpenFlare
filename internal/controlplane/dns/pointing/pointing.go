// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package pointing manages DNS records for linked sites and connection references.
package pointing

import (
	"context"
	"slices"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// CFPointingMemberContext contains the state needed to reconcile one member.
type CFPointingMemberContext struct {
	Member         model.CFPointingMember
	Group          model.CFPointingGroup
	DomainName     string
	ZoneName       string
	TargetNodeName string
	TargetNodeIP   string
}

// GetCFPointingMemberContext loads one member and the state used to reconcile it.
func GetCFPointingMemberContext(ctx context.Context, memberID uint) (*CFPointingMemberContext, error) {
	member, err := store.GetCFPointingMemberByID(ctx, memberID)
	if err != nil {
		return nil, err
	}
	group, err := store.GetCFPointingGroup(ctx, member.GroupID)
	if err != nil {
		return nil, err
	}
	domain, err := site.GetZoneDomainByID(ctx, member.ZoneDomainID)
	if err != nil {
		return nil, err
	}
	zone, err := site.GetZoneByID(ctx, domain.ZoneID)
	if err != nil {
		return nil, err
	}
	state := CFPointingMemberContext{Member: *member, Group: *group, DomainName: domain.Domain, ZoneName: zone.Domain}
	if group.TargetMode == "" || group.TargetMode == model.CFPointingTargetModeNode {
		target, err := node.GetNodeByID(ctx, group.ActiveNodeID)
		if err != nil {
			return nil, err
		}
		state.TargetNodeName, state.TargetNodeIP = target.Name, target.IP
	}
	return &state, nil
}

// CountCFPointingMembersByGroupID counts members whose site domains still exist.
func CountCFPointingMembersByGroupID(ctx context.Context, groupID uint) (int64, error) {
	var count int64
	err := db.WithinReadSnapshot(ctx, func(txCtx context.Context) error {
		ids, err := store.ListMemberDomainIDs(txCtx, &groupID)
		if err != nil {
			return err
		}
		count, err = site.CountZoneDomainsByIDs(txCtx, ids)
		return err
	})
	return count, err
}

// ListAvailableCFZoneDomains returns site domains that are available for pointing.
func ListAvailableCFZoneDomains(ctx context.Context) ([]model.ZoneDomain, error) {
	var available []model.ZoneDomain
	err := db.WithinReadSnapshot(ctx, func(txCtx context.Context) error {
		ids, err := store.ListMemberDomainIDs(txCtx, nil)
		if err != nil {
			return err
		}
		domains, err := site.ListZoneDomains(txCtx)
		if err != nil {
			return err
		}
		managed := make(map[uint]struct{}, len(ids))
		for _, id := range ids {
			managed[id] = struct{}{}
		}
		available = slices.DeleteFunc(domains, func(domain model.ZoneDomain) bool {
			_, exists := managed[domain.ID]
			return exists
		})
		return nil
	})
	return available, err
}

// RemoveUnusedAccountConnection validates references and clears the connection in the caller's transaction.
func RemoveUnusedAccountConnection(ctx context.Context, accountID uint) (bool, error) {
	return store.RemoveUnusedAccountConnection(ctx, accountID)
}

// DomainBindingIDs returns the managed member IDs indexed by site domain ID.
func DomainBindingIDs(ctx context.Context, domainIDs []uint) (map[uint]uint, error) {
	return store.DomainBindingIDs(ctx, domainIDs)
}

// DeleteDomainBinding cleans up local membership in the transaction deleting a site domain.
func DeleteDomainBinding(ctx context.Context, domainID uint) error {
	return store.DeleteDomainBinding(ctx, domainID)
}

// SmartDNSBinding describes a pointing group's selected policy and associated site domain IDs.
type SmartDNSBinding struct {
	GroupID    uint
	PolicyID   uint
	TargetHost string
	DomainIDs  []uint
}

// ListSmartDNSBindings returns enabled groups with a target host and a policy.
func ListSmartDNSBindings(ctx context.Context) ([]SmartDNSBinding, error) {
	rows, err := store.ListSmartDNSBindingRows(ctx)
	if err != nil {
		return nil, err
	}
	var bindings []SmartDNSBinding
	for _, row := range rows {
		if strings.TrimSpace(row.TargetHost) == "" {
			continue
		}
		if len(bindings) == 0 || bindings[len(bindings)-1].GroupID != row.GroupID {
			bindings = append(bindings, SmartDNSBinding{GroupID: row.GroupID, PolicyID: row.PolicyID, TargetHost: row.TargetHost})
		}
		if row.ZoneDomainID != nil && *row.ZoneDomainID != 0 {
			binding := &bindings[len(bindings)-1]
			binding.DomainIDs = append(binding.DomainIDs, *row.ZoneDomainID)
		}
	}
	return bindings, nil
}

// SmartDNSPolicyInUse reports whether a pointing group references the policy.
func SmartDNSPolicyInUse(ctx context.Context, policyID uint) (bool, error) {
	return store.SmartDNSPolicyInUse(ctx, policyID)
}
