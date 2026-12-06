// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// ListSmartDNSDomainRoutes connects enabled pointing policies to their current site domains.
func ListSmartDNSDomainRoutes(ctx context.Context) ([]protocol.DNSSnapshotDomainRoute, error) {
	bindings, err := pointing.ListSmartDNSBindings(ctx)
	if err != nil {
		return nil, err
	}
	var ids []uint
	for _, binding := range bindings {
		ids = append(ids, binding.DomainIDs...)
	}
	domains, err := site.DomainNames(ctx, ids)
	if err != nil {
		return nil, err
	}
	routes := make([]protocol.DNSSnapshotDomainRoute, 0, len(bindings))
	for _, binding := range bindings {
		route := protocol.DNSSnapshotDomainRoute{
			GroupID: binding.GroupID, PolicyID: binding.PolicyID,
			TargetHost: canonicalDNSRouteName(binding.TargetHost), MemberDomains: make([]string, 0, len(binding.DomainIDs)),
		}
		for _, id := range binding.DomainIDs {
			if domain := domains[id]; strings.TrimSpace(domain) != "" {
				route.MemberDomains = append(route.MemberDomains, canonicalDNSRouteName(domain))
			}
		}
		routes = append(routes, route)
	}
	return routes, nil
}

func canonicalDNSRouteName(domain string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
}
