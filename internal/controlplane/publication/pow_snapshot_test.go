// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package publication

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
)

func TestIndependentPoWPolicySnapshot(t *testing.T) {
	t.Cleanup(setupConfigVersionTestDB(t))
	ctx := context.Background()
	route := &model.ProxyRoute{SiteName: "standalone", OriginURL: "http://127.0.0.1:8080", Upstreams: `["http://127.0.0.1:8080"]`, Enabled: true}
	if err := cpsite.CreateProxyRouteRecord(ctx, route); err != nil {
		t.Fatal(err)
	}
	createSnapshotZoneDomains(t, ctx, route, "pow.example.com")
	config := edgeconfig.DefaultPoWConfig()
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := cpsecurity.SavePoWPolicy(ctx, model.OpenFlarePoWPolicy{RouteID: route.ID, Enabled: true, Config: string(raw)}); err != nil {
		t.Fatal(err)
	}
	bundle, err := buildCurrentConfigBundle(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.SnapshotRoutes) != 1 || !bundle.SnapshotRoutes[0].PoWEnabled || bundle.SnapshotRoutes[0].PoWConfig == nil {
		t.Fatalf("buildCurrentConfigBundle(independent PoW) routes = %+v, want published standalone policy", bundle.SnapshotRoutes)
	}
	if !strings.Contains(bundle.SnapshotJSON, `"pow_enabled":true`) {
		t.Error("buildCurrentConfigBundle(independent PoW) omitted challenge endpoints")
	}
}
