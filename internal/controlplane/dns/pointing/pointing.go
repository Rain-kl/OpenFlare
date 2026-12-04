// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package pointing manages DNS records for linked sites and connection references.
package pointing

import (
	"context"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing/internal/store"
)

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
