// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	"github.com/Rain-kl/OpenFlare/pkg/geoip/iputil"
)

// IPGroupTag deliberately omits membership, subscription credentials and rules.
type IPGroupTag struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

// IPGroupTags resolves current membership for one page of observed IPs, in input order.
// Sort the small page once, not the possibly large subscription lists. A prefix
// covers a contiguous run starting at the first address at or above its base.
func IPGroupTags(ctx context.Context, addresses []string) ([][]IPGroupTag, error) {
	type observed struct {
		addr  netip.Addr
		index int
	}
	page := make([]observed, 0, len(addresses))
	tags := make([][]IPGroupTag, len(addresses))
	for i, raw := range addresses {
		if addr, err := netip.ParseAddr(raw); err == nil && addr.Zone() == "" {
			page = append(page, observed{addr.Unmap(), i})
		}
	}
	if len(page) == 0 {
		return tags, nil
	}
	slices.SortFunc(page, func(a, b observed) int { return a.addr.Compare(b.addr) })
	groups, err := store.EnabledIPGroupMembers(ctx)
	if err != nil {
		return nil, err
	}
	for _, group := range groups {
		var members []string
		if err := json.Unmarshal([]byte(group.IPList), &members); err != nil {
			return nil, fmt.Errorf("read IP group %d members: %w", group.ID, err)
		}
		for _, member := range members {
			prefix, err := iputil.ParseAddressRange(member)
			if err != nil {
				continue // Ignore non-address entries in historic groups.
			}
			start, _ := slices.BinarySearchFunc(page, prefix.Addr(), func(a observed, b netip.Addr) int {
				return a.addr.Compare(b)
			})
			for _, row := range page[start:] {
				if !prefix.Contains(row.addr) {
					break
				}
				matches := tags[row.index]
				if len(matches) == 0 || matches[len(matches)-1].ID != group.ID {
					tags[row.index] = append(matches, IPGroupTag{ID: group.ID, Name: group.Name})
				}
			}
		}
	}
	return tags, nil
}
