// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
)

func TestIndependentPoWPolicySnapshot(t *testing.T) {
	t.Cleanup(setupConfigVersionTestDB(t))
	ctx := context.Background()
	route := &cpsite.ProxyRoute{SiteName: "standalone", OriginURL: "http://127.0.0.1:8080", Upstreams: `["http://127.0.0.1:8080"]`, Enabled: true}
	if err := cpsite.CreateProxyRouteRecord(ctx, route); err != nil {
		t.Fatal(err)
	}
	createSnapshotZoneDomains(t, ctx, route, "pow.example.com")
	config := edgeconfig.DefaultPoWConfig()
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := cpsecurity.SavePoWPolicy(ctx, cpsecurity.PoWPolicy{RouteID: route.ID, Enabled: true, Config: string(raw)}); err != nil {
		t.Fatal(err)
	}
	bundle, err := buildCurrentConfigBundle(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var document edgeconfig.Document
	if err := json.Unmarshal([]byte(bundle.SnapshotJSON), &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Routes) != 1 || !document.Routes[0].PoWEnabled || document.Routes[0].PoWConfig == nil {
		t.Fatalf("buildCurrentConfigBundle(independent PoW) routes = %+v, want published standalone policy", document.Routes)
	}
	if !strings.Contains(bundle.SnapshotJSON, `"pow_enabled":true`) {
		t.Error("buildCurrentConfigBundle(independent PoW) omitted challenge endpoints")
	}
}
