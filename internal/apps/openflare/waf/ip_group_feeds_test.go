// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"fmt"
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
		var dueFeed *cpsecurity.WAFIPGroup
		for _, item := range due {
			if item.ID == group.ID {
				dueFeed = item
				break
			}
		}
		require.NotNil(t, dueFeed)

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
		require.NoError(t, cpsecurity.UpdateWAFIPGroup(ctx, dueFeed))
		body = `{"prefixes":[]}`
		_, err = syncIPGroupSubscription(ctx, dueFeed, time.Now().UTC().Add(time.Second))
		require.Error(t, err)
		got, err := GetIPGroup(ctx, group.ID)
		require.NoError(t, err)
		require.Equal(t, "failed", got.LastSyncStatus)
		require.Equal(t, []string{"192.0.2.0/24", "2001:db8::/32"}, got.IPList)

		// A valid JSON fragment is still not a complete provider snapshot.
		status = http.StatusPartialContent
		body = `{"prefixes":[{"ipv4Prefix":"198.51.100.0/24"}]}`
		_, err = syncIPGroupSubscription(ctx, dueFeed, time.Now().UTC().Add(2*time.Second))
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

// Reconfigure the group after the HTTP request has started, before its response
// can be applied. The stale feed must neither publish members nor claim success.
func TestIPGroupLateSubscription(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, database *gorm.DB) {
		ctx := t.Context()
		router := newWAFTestRouter()
		prior := ipGroupSubscriptionClient
		t.Cleanup(func() { ipGroupSubscriptionClient = prior })
		syncDuring := func(id uint, edit func(), body string) {
			t.Helper()
			ipGroupSubscriptionClient = &http.Client{Transport: feedTransport(func(*http.Request) (*http.Response, error) {
				edit()
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			rec := performWAFJSONRequest(router, http.MethodPost, fmt.Sprintf("/ip-groups/%d/sync", id), nil)
			require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		}

		in := IPGroupInput{Type: "subscription", Name: "Custom", Enabled: true, SubscriptionURL: "https://old.example/ips", SubscriptionFormat: "text"}
		group, err := CreateIPGroup(ctx, in)
		require.NoError(t, err)
		syncDuring(group.ID, func() {
			in.SubscriptionURL, in.SubscriptionFormat = "https://new.example/ips", "json"
			in.IPList = []string{"203.0.113.14"}
			_, editErr := UpdateIPGroup(ctx, group.ID, in)
			require.NoError(t, editErr)
		}, "192.0.2.1\n")
		got, err := GetIPGroup(ctx, group.ID)
		require.NoError(t, err)
		require.Equal(t, in.SubscriptionFormat, got.SubscriptionFormat)
		require.Equal(t, in.IPList, got.IPList)
		require.Empty(t, got.LastSyncedAt)

		// Imported groups can carry the SQL default timestamp instead of
		// the driver-specific format used by newer admin writes.
		require.NoError(t, database.Exec("UPDATE of_waf_ip_groups SET updated_at = CURRENT_TIMESTAMP WHERE id = ?", group.ID).Error)
		ipGroupSubscriptionClient = &http.Client{Transport: feedTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`["192.0.2.18"]`))}, nil
		})}
		fresh, err := SyncIPGroup(ctx, group.ID)
		require.NoError(t, err)
		require.Equal(t, []string{"192.0.2.18"}, fresh.Group.IPList)

		groups, err := ListIPGroups(ctx)
		require.NoError(t, err)
		for _, feed := range groups {
			if feed.BuiltinKey != "bingbot" {
				continue
			}
			opts := IPGroupInput{Name: feed.Name, Type: feed.Type, Enabled: true, SyncIntervalMinutes: 60}
			_, err = UpdateIPGroup(ctx, feed.ID, opts)
			require.NoError(t, err)
			syncDuring(feed.ID, func() {
				opts.Enabled = false
				_, editErr := UpdateIPGroup(ctx, feed.ID, opts)
				require.NoError(t, editErr)
			}, `{"prefixes":[{"ipv4Prefix":"192.0.2.1/32"}]}`)
			after, readErr := GetIPGroup(ctx, feed.ID)
			require.NoError(t, readErr)
			require.False(t, after.Enabled)
			require.Empty(t, after.IPList)
			require.Empty(t, after.LastSyncedAt)
			return
		}
		t.Fatal("official feed not found")
	})
}
