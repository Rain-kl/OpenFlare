// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"encoding/json"
	"errors"
	"net/netip"
	"strings"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
)

var errOfficialFeed = errors.New("official subscription is empty or has an unexpected format")

type feedRanges struct {
	V4 []string `json:"ipv4_cidrs"`
	V6 []string `json:"ipv6_cidrs"`
}

func updateOfficialSubscription(group *cpsecurity.WAFIPGroup, input IPGroupInput) (*cpsecurity.WAFIPGroup, error) {
	if input.Name != group.Name || input.Type != group.Type || len(input.IPList) != 0 ||
		(input.SubscriptionURL != "" && input.SubscriptionURL != group.SubscriptionURL) ||
		(input.SubscriptionFormat != "" && input.SubscriptionFormat != group.SubscriptionFormat) ||
		input.SubscriptionMappingRule != "" {
		return nil, errors.New("official subscription source and membership are read-only")
	}
	group.Enabled = input.Enabled
	group.SyncIntervalMinutes = normalizeIPGroupSyncInterval(input.SyncIntervalMinutes)
	return group, nil
}

// Official feeds have fixed schemas. Never recurse through unrelated JSON
// fields or publish a partial list when a publisher changes its document.
func parseGroupFeed(group *cpsecurity.WAFIPGroup, content []byte) ([]string, error) {
	if group.BuiltinKey == "" {
		return parseIPGroupSubscription(content, group.SubscriptionFormat, group.SubscriptionMappingRule)
	}
	var ranges feedRanges
	switch group.BuiltinKey {
	case "cloudflare_cdn":
		var payload struct {
			Success bool       `json:"success"`
			Result  feedRanges `json:"result"`
		}
		if json.Unmarshal(content, &payload) != nil || !payload.Success || len(payload.Result.V4) == 0 || len(payload.Result.V6) == 0 {
			return nil, errOfficialFeed
		}
		ranges = payload.Result
	case "cloudflare_warp":
		var err error
		ranges, err = warpIngressRanges(string(content))
		if err != nil {
			return nil, err
		}
	default:
		var payload struct {
			Prefixes []struct {
				V4 string `json:"ipv4Prefix"`
				V6 string `json:"ipv6Prefix"`
			} `json:"prefixes"`
		}
		if json.Unmarshal(content, &payload) != nil || len(payload.Prefixes) == 0 {
			return nil, errOfficialFeed
		}
		for _, prefix := range payload.Prefixes {
			switch {
			case prefix.V4 != "" && prefix.V6 == "":
				ranges.V4 = append(ranges.V4, prefix.V4)
			case prefix.V6 != "" && prefix.V4 == "":
				ranges.V6 = append(ranges.V6, prefix.V6)
			default:
				return nil, errOfficialFeed
			}
		}
	}
	return ranges.validated()
}

func (ranges feedRanges) validated() ([]string, error) {
	out := make([]string, 0, len(ranges.V4)+len(ranges.V6))
	for _, item := range append(ranges.V4, ranges.V6...) {
		prefix, err := netip.ParsePrefix(item)
		wantV4 := len(out) < len(ranges.V4)
		if err != nil || prefix.Bits() == 0 || prefix != prefix.Masked() || prefix.Addr().Is4() != wantV4 || prefix.Addr().Is4In6() {
			return nil, errOfficialFeed
		}
		out = append(out, prefix.String())
	}
	return sortedUnique(out), nil
}

// Only take the public WireGuard/MASQUE ingress tables, not DoH endpoints,
// consumer examples or the separate FedRAMP table. These are not exits.
func warpIngressRanges(markdown string) (feedRanges, error) {
	_, section, _ := strings.Cut(markdown, "## Cloudflare One Client ingress IP\n")
	section, _, _ = strings.Cut(section, "\n## ")
	var ranges feedRanges
	for _, protocol := range []string{"WireGuard", "MASQUE"} {
		_, table, _ := strings.Cut(section, "### "+protocol+"\n\n")
		table, _, _ = strings.Cut(table, "\n\n")
		v4, v6 := warpTablePrefix(table, "IPv4"), warpTablePrefix(table, "IPv6")
		if v4 == "" || v6 == "" {
			return feedRanges{}, errOfficialFeed
		}
		ranges.V4 = append(ranges.V4, v4)
		ranges.V6 = append(ranges.V6, v6)
	}
	return ranges, nil
}

func warpTablePrefix(table, family string) string {
	_, row, _ := strings.Cut(table, "| "+family+" address | `")
	prefix, _, found := strings.Cut(row, "` |")
	if !found {
		return ""
	}
	return prefix
}
