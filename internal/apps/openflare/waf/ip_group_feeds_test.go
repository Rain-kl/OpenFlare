// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOfficialFeedFormats(t *testing.T) {
	parse := func(key, text string) ([]string, error) {
		return parseGroupFeed(&cpsecurity.WAFIPGroup{BuiltinKey: key}, []byte(text))
	}
	cdn := `{"success":true,"result":{"ipv4_cidrs":["192.0.2.0/24"],"ipv6_cidrs":["2001:db8::/32"],"etag":"198.51.100.0/24"}}`
	ips, err := parse("cloudflare_cdn", cdn)
	require.NoError(t, err)
	require.Equal(t, []string{"192.0.2.0/24", "2001:db8::/32"}, ips)
	for _, malformed := range []string{strings.Replace(cdn, "true", "false", 1), strings.Replace(cdn, "ipv6_cidrs", "renamed", 1)} {
		_, err = parse("cloudflare_cdn", malformed)
		require.Error(t, err)
	}
	warp := "## Cloudflare One Client ingress IP\n\n### WireGuard\n\n" +
		"| IPv4 address | `192.0.2.0/24` |\n| IPv6 address | `2001:db8::/48` |\n\n" +
		"### MASQUE\n\n| IPv4 address | `198.51.100.0/24` |\n| IPv6 address | `2001:db8:1::/48` |\n\n" +
		"<details>\n| IPv4 address | `203.0.113.0/24` |\n</details>\n"
	ips, err = parse("cloudflare_warp", warp)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"192.0.2.0/24", "198.51.100.0/24", "2001:db8::/48", "2001:db8:1::/48"}, ips)
	_, err = parse("cloudflare_warp", strings.Replace(warp, "MASQUE", "Unknown", 1))
	require.Error(t, err)
	for _, raw := range []string{`{}`, `{"prefixes":[]}`, `{"prefixes":[{"ipv4Prefix":"::/0"}]}`,
		`{"prefixes":[{"ipv6Prefix":"192.0.2.0/24"}]}`, `{"prefixes":[{"ipv4Prefix":"0.0.0.0/0"}]}`,
		`{"prefixes":[{"ipv4Prefix":"192.0.2.0/24"},{"description":"not a CIDR"}]}`} {
		_, err = parse("bingbot", raw)
		require.Error(t, err)
	}
}

type feedTransport func(*http.Request) (*http.Response, error)

func (f feedTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOfficialSubscriptions(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, _ *gorm.DB) {
		ctx := t.Context()
		groups, err := ListIPGroups(ctx)
		require.NoError(t, err)
		feeds := make(map[string]IPGroupView)
		for _, group := range groups {
			if group.Type == "subscription" && group.BuiltinKey != "" {
				require.False(t, group.Enabled)
				require.Empty(t, group.IPList)
				require.Zero(t, group.ReferencedByRuleCount)
				require.True(t, strings.HasPrefix(group.SubscriptionURL, "https://"))
				feeds[group.BuiltinKey] = group
			}
		}
		require.Len(t, feeds, 12)
		group := feeds["bingbot"]
		require.Equal(t, "https://www.bing.com/toolbox/bingbot.json", group.SubscriptionURL)
		input := IPGroupInput{Type: group.Type, Name: group.Name, Enabled: true, SyncIntervalMinutes: 60}
		input.SubscriptionURL = "https://example.com/feed"
		_, err = UpdateIPGroup(ctx, group.ID, input)
		require.Error(t, err)
		input.SubscriptionURL = ""
		_, err = UpdateIPGroup(ctx, group.ID, input)
		require.NoError(t, err)
		require.Error(t, DeleteIPGroup(ctx, group.ID))
		due, err := cpsecurity.ListDueWAFIPGroups(ctx, time.Now().UTC())
		require.NoError(t, err)
		require.Len(t, due, 1)
		require.Equal(t, group.ID, due[0].ID)

		body := `{"prefixes":[{"ipv4Prefix":"192.0.2.0/24"},{"ipv6Prefix":"2001:db8::/32"},{"ipv4Prefix":"192.0.2.0/24"}]}`
		status := http.StatusOK
		prior := ipGroupSubscriptionClient
		t.Cleanup(func() { ipGroupSubscriptionClient = prior })
		ipGroupSubscriptionClient = &http.Client{Transport: feedTransport(func(req *http.Request) (*http.Response, error) {
			require.Equal(t, group.SubscriptionURL, req.URL.String())
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		require.NoError(t, SyncDueWAFIPGroups(ctx))
		tags, err := cpsecurity.IPGroupTags(ctx, []string{"192.0.2.1", "2001:db8::1"})
		require.NoError(t, err)
		require.Equal(t, []cpsecurity.IPGroupTag{{ID: group.ID, Name: group.Name}}, tags[0])
		require.Equal(t, tags[0], tags[1])
		// Both a delayed settings save and a failed sync started before
		// the successful refresh must preserve the new members.
		require.NoError(t, cpsecurity.UpdateWAFIPGroup(ctx, due[0]))
		body = `{"prefixes":[]}`
		_, err = syncIPGroupSubscription(ctx, due[0], time.Now().UTC().Add(time.Second))
		require.Error(t, err)
		got, err := GetIPGroup(ctx, group.ID)
		require.NoError(t, err)
		require.Equal(t, "failed", got.LastSyncStatus)
		require.Equal(t, []string{"192.0.2.0/24", "2001:db8::/32"}, got.IPList)

		// A valid JSON fragment is still not a complete provider snapshot.
		status = http.StatusPartialContent
		body = `{"prefixes":[{"ipv4Prefix":"198.51.100.0/24"}]}`
		_, err = syncIPGroupSubscription(ctx, due[0], time.Now().UTC().Add(2*time.Second))
		require.Error(t, err)
		afterPartial, err := GetIPGroup(ctx, group.ID)
		require.NoError(t, err)
		require.Equal(t, got.IPList, afterPartial.IPList)

		input.Enabled = false
		got, err = UpdateIPGroup(ctx, group.ID, input)
		require.NoError(t, err)
		require.Len(t, got.IPList, 2)
		tags, err = cpsecurity.IPGroupTags(ctx, []string{"192.0.2.1"})
		require.NoError(t, err)
		require.Empty(t, tags[0])
	})
}
