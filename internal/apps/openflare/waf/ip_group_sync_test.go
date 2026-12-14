// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupIPGroupSyncTestDB(t *testing.T) func() {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(
		&fixtures.OpenFlareWAFRuleGroup{},
		&fixtures.OpenFlareWAFIPGroup{},
	))

	db.SetDB(sqliteDB)
	testhelper.SetupLogStoresForTest(t)
	return func() {
		db.SetDB(nil)
	}
}

func TestParseIPGroupSubscriptionParsers(t *testing.T) {
	textItems, err := parseIPGroupSubscription([]byte("# comment\n203.0.113.10\n\n198.51.100.0/24\n"), "text", "")
	require.NoError(t, err)
	require.Len(t, textItems, 2)
	assert.Equal(t, "198.51.100.0/24", textItems[0])
	assert.Equal(t, "203.0.113.10", textItems[1])

	jsonItems, err := parseIPGroupSubscription([]byte(`{"data":{"items":[{"ip":"203.0.113.11"},{"ip":"203.0.113.12"}]}}`), "json", "data.items[].ip")
	require.NoError(t, err)
	require.Len(t, jsonItems, 2)
	assert.Equal(t, "203.0.113.11", jsonItems[0])
	assert.Equal(t, "203.0.113.12", jsonItems[1])
}

func TestSyncIPGroupDownloadsSubscription(t *testing.T) {
	cleanup := setupIPGroupSyncTestDB(t)
	defer cleanup()
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("203.0.113.20\n"))
	}))
	defer server.Close()
	priorClient := ipGroupSubscriptionClient
	ipGroupSubscriptionClient = server.Client()
	t.Cleanup(func() { ipGroupSubscriptionClient = priorClient })

	group, err := CreateIPGroup(ctx, IPGroupInput{
		Name:                "subscription",
		Type:                wafIPGroupTypeSubscription,
		Enabled:             true,
		SubscriptionURL:     server.URL,
		SubscriptionFormat:  wafIPGroupSubscriptionFormatText,
		SyncIntervalMinutes: 10,
	})
	require.NoError(t, err)

	result, err := SyncIPGroup(ctx, group.ID)
	require.NoError(t, err)
	require.Equal(t, 1, result.IPCount)
	assert.Equal(t, "203.0.113.20", result.Group.IPList[0])
	assert.Equal(t, "success", result.Status)
}

func TestSyncIPGroupAutomaticExprRules(t *testing.T) {
	cleanup := setupIPGroupSyncTestDB(t)
	defer cleanup()
	ctx := context.Background()

	now := time.Now().UTC()
	seedWAFAccessLogs(t, ctx, now, "203.0.113.10", "app.example.com", 101, 81)
	seedWAFAccessLogs(t, ctx, now, "203.0.113.11", "198.51.100.10", 60, 0)
	seedWAFAccessLogs(t, ctx, now, "203.0.113.12", "app.example.com", 120, 10)

	group, err := CreateIPGroup(ctx, IPGroupInput{
		Name:    "auto blacklist",
		Type:    wafIPGroupTypeAutomatic,
		Enabled: true,
		AutoConfig: json.RawMessage(`{
			"lookback": "60m",
			"rules": [
				{"name":"单 IP 404 高频扫描","expr":"request_count > 100 && StatusRatio(404) >= 0.8"},
				{"name":"单 IP 直连访问异常","expr":"ip_host_count > 50 && ip_host_ratio > 0.5"}
			]
		}`),
	})
	require.NoError(t, err)

	result, err := SyncIPGroup(ctx, group.ID)
	require.NoError(t, err)
	require.Equal(t, 2, result.IPCount)

	want := map[string]bool{"203.0.113.10": true, "203.0.113.11": true}
	for _, item := range result.Group.IPList {
		assert.True(t, want[item], "unexpected matched IP %s", item)
		delete(want, item)
	}
	assert.Empty(t, want)
}

func TestTestIPGroupAutoConfigReturnsMatchedIPs(t *testing.T) {
	cleanup := setupIPGroupSyncTestDB(t)
	defer cleanup()
	ctx := context.Background()

	now := time.Now().UTC()
	seedWAFAccessLogs(t, ctx, now, "203.0.113.10", "app.example.com", 101, 81)
	seedWAFAccessLogs(t, ctx, now, "203.0.113.11", "198.51.100.10", 60, 0)
	seedWAFAccessLogs(t, ctx, now, "203.0.113.12", "app.example.com", 120, 10)

	result, err := TestIPGroupAutoConfig(ctx, IPGroupAutoTestInput{
		AutoConfig: json.RawMessage(`{
			"lookback": "1h",
			"rules": [
				{"name":"单 IP 404 高频扫描","expr":"request_count > 100 && StatusRatio(404) >= 0.8"},
				{"name":"单 IP 直连访问异常","expr":"ip_host_count > 50 && ip_host_ratio > 0.5"}
			]
		}`),
	})
	require.NoError(t, err)
	assert.Equal(t, 2, result.MatchedCount)
	assert.Equal(t, 2, result.RuleCount)
	assert.Equal(t, "1h", result.Lookback)

	want := map[string]bool{"203.0.113.10": true, "203.0.113.11": true}
	for _, item := range result.MatchedIPs {
		assert.True(t, want[item], "unexpected matched IP %s", item)
		delete(want, item)
	}
	assert.Empty(t, want)
}

func TestIPGroupAutomaticExcludesInternalIPs(t *testing.T) {
	t.Cleanup(setupIPGroupSyncTestDB(t))
	ctx := context.Background()
	now := time.Now().UTC()
	internalIPs := []string{
		"10.0.0.1", "172.16.0.1", "172.31.255.254", "192.168.1.1",
		"127.0.0.1", "169.254.1.1", "0.0.0.0", "224.0.0.1", "255.255.255.255",
		"fc00::1", "fd12:3456::1", "fe80::1", "::1", "::", "ff02::1",
		"::ffff:192.168.1.1", "::ffff:127.0.0.1",
	}
	for _, ip := range internalIPs {
		seedWAFAccessLogs(t, ctx, now, ip, "app.example.com", 1, 0)
	}
	seedWAFAccessLogs(t, ctx, now, "192.168.1.2:1234", "app.example.com", 1, 0)
	seedWAFAccessLogs(t, ctx, now, "[fd00::2]:1234", "app.example.com", 1, 0)
	publicIPs := []string{"1.1.1.1", "172.32.0.1", "2606:4700:4700::1111"}
	for _, ip := range publicIPs {
		seedWAFAccessLogs(t, ctx, now, ip, "app.example.com", 1, 0)
	}

	autoConfig := json.RawMessage(`{"lookback":"1h","ttl":-1,"rules":[{"expr":"request_count > 0"}]}`)
	preview, err := TestIPGroupAutoConfig(ctx, IPGroupAutoTestInput{AutoConfig: autoConfig})
	if err != nil {
		t.Fatalf("TestIPGroupAutoConfig(%s) error = %v", autoConfig, err)
	}
	if !slices.Equal(preview.MatchedIPs, publicIPs) || preview.MatchedCount != len(publicIPs) {
		t.Errorf("TestIPGroupAutoConfig(%s) matched = %v (count %d), want %v", autoConfig, preview.MatchedIPs, preview.MatchedCount, publicIPs)
	}

	view, err := CreateIPGroup(ctx, IPGroupInput{
		Name: "automatic public IPs", Type: wafIPGroupTypeAutomatic, Enabled: true, AutoConfig: autoConfig,
	})
	if err != nil {
		t.Fatalf("CreateIPGroup(automatic public IPs) error = %v", err)
	}
	group, err := cpsecurity.GetWAFIPGroupByID(ctx, view.ID)
	if err != nil {
		t.Fatalf("GetOpenFlareWAFIPGroupByID(%d) error = %v", view.ID, err)
	}
	capturedAt := now.Add(-24 * time.Hour)
	extIPs := make([]ipGroupExtIP, 0, len(internalIPs)+1)
	for _, ip := range internalIPs {
		extIPs = append(extIPs, ipGroupExtIP{IP: ip, CapturedAt: capturedAt})
	}
	extIPs = append(extIPs, ipGroupExtIP{IP: "8.8.8.8", CapturedAt: capturedAt})
	extJSON, err := json.Marshal(extIPs)
	if err != nil {
		t.Fatalf("json.Marshal(extIPs) error = %v", err)
	}
	group.ExtIPs = string(extJSON)
	if err := cpsecurity.UpdateWAFIPGroup(ctx, group); err != nil {
		t.Fatalf("UpdateOpenFlareWAFIPGroup(%d) error = %v", group.ID, err)
	}

	result, err := SyncIPGroup(ctx, group.ID)
	if err != nil {
		t.Fatalf("SyncIPGroup(%d) error = %v", group.ID, err)
	}
	wantIPs := append(slices.Clone(publicIPs), "8.8.8.8")
	slices.Sort(wantIPs)
	if !slices.Equal(result.Group.IPList, wantIPs) || result.IPCount != len(wantIPs) {
		t.Errorf("SyncIPGroup(%d) IPs = %v (count %d), want %v", group.ID, result.Group.IPList, result.IPCount, wantIPs)
	}
	gotExtIPs := make([]string, 0, len(result.Group.ExtIPs))
	for _, item := range result.Group.ExtIPs {
		gotExtIPs = append(gotExtIPs, item.IP)
	}
	slices.Sort(gotExtIPs)
	if !slices.Equal(gotExtIPs, wantIPs) {
		t.Errorf("SyncIPGroup(%d) ExtIPs = %v, want %v", group.ID, gotExtIPs, wantIPs)
	}
}

func TestListDueOpenFlareWAFIPGroups(t *testing.T) {
	cleanup := setupIPGroupSyncTestDB(t)
	defer cleanup()
	ctx := context.Background()

	past := time.Now().UTC().Add(-time.Hour)
	future := time.Now().UTC().Add(time.Hour)

	dueAuto := &cpsecurity.WAFIPGroup{
		Name: "due auto", Type: wafIPGroupTypeAutomatic, Enabled: true,
		IPList: "[]", AutoConfig: "{}", ExtIPs: "[]", NextSyncAt: &past,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, dueAuto))

	futureAuto := &cpsecurity.WAFIPGroup{
		Name: "future auto", Type: wafIPGroupTypeAutomatic, Enabled: true,
		IPList: "[]", AutoConfig: "{}", ExtIPs: "[]", NextSyncAt: &future,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, futureAuto))

	dueSub := &cpsecurity.WAFIPGroup{
		Name: "due sub", Type: wafIPGroupTypeSubscription, Enabled: true,
		IPList: "[]", AutoConfig: "{}", ExtIPs: "[]",
		SubscriptionURL: "https://example.com/list", NextSyncAt: &past,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, dueSub))

	manual := &cpsecurity.WAFIPGroup{
		Name: "manual", Type: wafIPGroupTypeManual, Enabled: true,
		IPList: "[]", AutoConfig: "{}", ExtIPs: "[]", NextSyncAt: &past,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, manual))

	groups, err := cpsecurity.ListDueWAFIPGroups(ctx, time.Now().UTC())
	require.NoError(t, err)
	require.Len(t, groups, 2)
	ids := []uint{groups[0].ID, groups[1].ID}
	assert.Contains(t, ids, dueAuto.ID)
	assert.Contains(t, ids, dueSub.ID)
}

func seedWAFAccessLogs(t *testing.T, ctx context.Context, loggedAt time.Time, remoteAddr string, host string, total int, notFound int) {
	t.Helper()
	records := make([]*model.OpenFlareAccessLog, 0, total)
	for i := 0; i < total; i++ {
		statusCode := http.StatusOK
		if i < notFound {
			statusCode = http.StatusNotFound
		}
		records = append(records, &model.OpenFlareAccessLog{
			NodeID:     "node-waf-auto",
			LoggedAt:   loggedAt.Add(-time.Duration(i%30) * time.Second),
			RemoteAddr: remoteAddr,
			Host:       host,
			Path:       "/probe",
			StatusCode: statusCode,
		})
	}
	require.NoError(t, testhelper.SeedAccessLogs(ctx, records))
}

func TestParseIPGroupAutoConfigLookback(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string
		wantDur time.Duration
		wantErr bool
	}{
		{name: "duration 60m", raw: `{"lookback":"60m","rules":[]}`, want: "1h", wantDur: time.Hour},
		{name: "duration 1h", raw: `{"lookback":"1h","rules":[]}`, want: "1h", wantDur: time.Hour},
		{name: "duration 30m", raw: `{"lookback":"30m","rules":[]}`, want: "30m", wantDur: 30 * time.Minute},
		{name: "duration 1m no min floor", raw: `{"lookback":"1m","rules":[]}`, want: "1m", wantDur: time.Minute},
		{name: "legacy minutes", raw: `{"lookback_minutes":45,"rules":[]}`, want: "45m", wantDur: 45 * time.Minute},
		{name: "default empty", raw: `{"rules":[]}`, want: "1h", wantDur: time.Hour},
		{name: "invalid", raw: `{"lookback":"abc","rules":[]}`, wantErr: true},
		{name: "zero lookback uses default", raw: `{"lookback":"","rules":[]}`, want: "1h", wantDur: time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := parseIPGroupAutoConfig(json.RawMessage(tc.raw))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseIPGroupAutoConfig(%s) error = nil, want error", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseIPGroupAutoConfig(%s) error = %v", tc.raw, err)
			}
			if cfg.Lookback != tc.want {
				t.Errorf("Lookback = %q, want %q", cfg.Lookback, tc.want)
			}
			if cfg.lookbackDuration != tc.wantDur {
				t.Errorf("lookbackDuration = %v, want %v", cfg.lookbackDuration, tc.wantDur)
			}
		})
	}
}

func TestCountStatusMatchesSupportsClassTokens(t *testing.T) {
	counts := map[int]int{
		200: 10,
		201: 5,
		404: 20,
		403: 10,
		500: 4,
		502: 1,
	}
	cases := []struct {
		name string
		code any
		want int
	}{
		{name: "exact int", code: 404, want: 20},
		{name: "exact string", code: "403", want: 10},
		{name: "2xx class", code: "2xx", want: 15},
		{name: "4xx class upper", code: "4XX", want: 30},
		{name: "5xx class", code: "5xx", want: 5},
		{name: "unknown class", code: "9xx", want: 0},
		{name: "invalid token", code: "abc", want: 0},
		{name: "float exact", code: float64(200), want: 10},
		{name: "float non-int", code: 200.5, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := countStatusMatches(counts, tc.code)
			if got != tc.want {
				t.Errorf("countStatusMatches(%v) = %d, want %d", tc.code, got, tc.want)
			}
		})
	}
}

func TestStatusRatioClassTokenInExpr(t *testing.T) {
	cleanup := setupIPGroupSyncTestDB(t)
	defer cleanup()
	ctx := context.Background()

	now := time.Now().UTC()
	// 100 requests, 80 of which are 404 → 4xx ratio 0.8
	seedWAFAccessLogs(t, ctx, now, "203.0.113.40", "app.example.com", 100, 80)
	// mostly OK → should not match
	seedWAFAccessLogs(t, ctx, now, "203.0.113.41", "app.example.com", 100, 10)

	result, err := TestIPGroupAutoConfig(ctx, IPGroupAutoTestInput{
		AutoConfig: json.RawMessage(`{
			"lookback": "60m",
			"rules": [
				{"name":"高 4xx 占比","expr":"request_count >= 100 && StatusRatio(\"4xx\") >= 0.8"}
			]
		}`),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, result.MatchedCount)
	require.Len(t, result.MatchedIPs, 1)
	assert.Equal(t, "203.0.113.40", result.MatchedIPs[0])
}

func TestParseIPGroupAutoConfigTTL(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantTTL int
		wantErr string
	}{
		{name: "omitted defaults to permanent", raw: `{"lookback":"1h","rules":[]}`, wantTTL: -1},
		{name: "null defaults to permanent", raw: `{"lookback":"1h","ttl":null,"rules":[]}`, wantTTL: -1},
		{name: "zero normalizes to permanent", raw: `{"lookback":"1h","ttl":0,"rules":[]}`, wantTTL: -1},
		{name: "minus one stays permanent", raw: `{"lookback":"1h","ttl":-1,"rules":[]}`, wantTTL: -1},
		{name: "positive seconds", raw: `{"lookback":"1h","ttl":3600,"rules":[]}`, wantTTL: 3600},
		{name: "below minus one rejected", raw: `{"lookback":"1h","ttl":-2,"rules":[]}`, wantErr: "ttl must be -1"},
		{name: "string rejected", raw: `{"lookback":"1h","ttl":"1h","rules":[]}`, wantErr: "ttl must be -1"},
		{name: "decimal rejected", raw: `{"lookback":"1h","ttl":1.5,"rules":[]}`, wantErr: "ttl must be -1"},
		{name: "exceeds max rejected", raw: `{"lookback":"1h","ttl":315360001,"rules":[]}`, wantErr: "ttl must not exceed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := parseIPGroupAutoConfig(json.RawMessage(tc.raw))
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantTTL, cfg.TTL)
		})
	}
}

func TestSyncIPGroupAutomaticTTLRefreshAndExpiry(t *testing.T) {
	cleanup := setupIPGroupSyncTestDB(t)
	defer cleanup()
	ctx := context.Background()

	t0 := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	seedWAFAccessLogs(t, ctx, t0.Add(-5*time.Second), "203.0.113.10", "app.example.com", 5, 5)
	seedWAFAccessLogs(t, ctx, t0.Add(-5*time.Second), "203.0.113.11", "app.example.com", 5, 5)

	created, err := CreateIPGroup(ctx, IPGroupInput{
		Name:    "auto ttl group",
		Type:    wafIPGroupTypeAutomatic,
		Enabled: true,
		AutoConfig: json.RawMessage(`{
			"lookback": "10m",
			"ttl": 3600,
			"rules": [{"name":"any","expr":"request_count >= 5"}]
		}`),
	})
	require.NoError(t, err)

	group, err := cpsecurity.GetWAFIPGroupByID(ctx, created.ID)
	require.NoError(t, err)
	res0, err := syncIPGroupAutomatic(ctx, group, t0)
	require.NoError(t, err)
	assert.Equal(t, []string{"203.0.113.10", "203.0.113.11"}, res0.Group.IPList)
	require.Len(t, res0.Group.ExtIPs, 2)

	// Re-hit only 203.0.113.10 at t0+30m: its captured_at resets to t1 while 203.0.113.11 keeps t0.
	t1 := t0.Add(30 * time.Minute)
	seedWAFAccessLogs(t, ctx, t1.Add(-5*time.Second), "203.0.113.10", "app.example.com", 5, 5)
	group, err = cpsecurity.GetWAFIPGroupByID(ctx, created.ID)
	require.NoError(t, err)
	res1, err := syncIPGroupAutomatic(ctx, group, t1)
	require.NoError(t, err)
	assert.Equal(t, []string{"203.0.113.10", "203.0.113.11"}, res1.Group.IPList)
	capturedByIP := make(map[string]string, len(res1.Group.ExtIPs))
	for _, ext := range res1.Group.ExtIPs {
		capturedByIP[ext.IP] = ext.CapturedAt
	}
	assert.Equal(t, t1.Format(time.RFC3339), capturedByIP["203.0.113.10"])
	assert.Equal(t, t0.Format(time.RFC3339), capturedByIP["203.0.113.11"])

	// At t0+60m (exact expiration boundary for 203.0.113.11), 203.0.113.11 is removed while renewed 203.0.113.10 stays.
	t2 := t0.Add(60 * time.Minute)
	group, err = cpsecurity.GetWAFIPGroupByID(ctx, created.ID)
	require.NoError(t, err)
	res2, err := syncIPGroupAutomatic(ctx, group, t2)
	require.NoError(t, err)
	assert.Equal(t, []string{"203.0.113.10"}, res2.Group.IPList)
	require.Len(t, res2.Group.ExtIPs, 1)
	assert.Equal(t, "203.0.113.10", res2.Group.ExtIPs[0].IP)

	// At t1+60m, renewed 203.0.113.10 also expires and is removed.
	t3 := t1.Add(60 * time.Minute)
	group, err = cpsecurity.GetWAFIPGroupByID(ctx, created.ID)
	require.NoError(t, err)
	res3, err := syncIPGroupAutomatic(ctx, group, t3)
	require.NoError(t, err)
	assert.Empty(t, res3.Group.IPList)
	assert.Empty(t, res3.Group.ExtIPs)
}

func TestSyncDueWAFIPGroupsPrunesExpiredBeforeNextSync(t *testing.T) {
	cleanup := setupIPGroupSyncTestDB(t)
	defer cleanup()
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Second)
	future := now.Add(12 * time.Hour)

	ttlExtJSON, err := json.Marshal([]ipGroupExtIP{
		{IP: "203.0.113.50", CapturedAt: now.Add(-2 * time.Hour)},
		{IP: "203.0.113.51", CapturedAt: now.Add(-10 * time.Minute)},
	})
	require.NoError(t, err)
	ttlGroup := &cpsecurity.WAFIPGroup{
		Name:                "auto-ttl-not-due",
		Type:                wafIPGroupTypeAutomatic,
		Enabled:             true,
		IPList:              `["203.0.113.50","203.0.113.51"]`,
		AutoConfig:          `{"lookback":"1h","ttl":3600,"rules":[{"expr":"request_count > 100"}]}`,
		ExtIPs:              string(ttlExtJSON),
		SyncIntervalMinutes: 1440,
		NextSyncAt:          &future,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, ttlGroup))

	permExtJSON, err := json.Marshal([]ipGroupExtIP{
		{IP: "203.0.113.60", CapturedAt: now.Add(-48 * time.Hour)},
	})
	require.NoError(t, err)
	permGroup := &cpsecurity.WAFIPGroup{
		Name:                "auto-permanent-not-due",
		Type:                wafIPGroupTypeAutomatic,
		Enabled:             true,
		IPList:              `["203.0.113.60"]`,
		AutoConfig:          `{"lookback":"1h","ttl":-1,"rules":[{"expr":"request_count > 100"}]}`,
		ExtIPs:              string(permExtJSON),
		SyncIntervalMinutes: 1440,
		NextSyncAt:          &future,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, permGroup))

	require.NoError(t, SyncDueWAFIPGroups(ctx))

	ttlAfter, err := cpsecurity.GetWAFIPGroupByID(ctx, ttlGroup.ID)
	require.NoError(t, err)
	ipsAfter, err := cpsecurity.DecodeWAFIPList(ttlAfter.IPList)
	require.NoError(t, err)
	assert.Equal(t, []string{"203.0.113.51"}, ipsAfter)
	extAfter, err := decodeIPGroupExtIPs(ttlAfter.ExtIPs)
	require.NoError(t, err)
	require.Len(t, extAfter, 1)
	assert.Equal(t, "203.0.113.51", extAfter[0].IP)
	assert.Nil(t, ttlAfter.LastSyncedAt)
	require.NotNil(t, ttlAfter.NextSyncAt)
	assert.True(t, ttlAfter.NextSyncAt.Equal(future))

	permAfter, err := cpsecurity.GetWAFIPGroupByID(ctx, permGroup.ID)
	require.NoError(t, err)
	permIPs, err := cpsecurity.DecodeWAFIPList(permAfter.IPList)
	require.NoError(t, err)
	assert.Equal(t, []string{"203.0.113.60"}, permIPs)
}
