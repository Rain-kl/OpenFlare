// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"net"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	pkggeoip "github.com/Rain-kl/OpenFlare/pkg/geoip"
)

type fakeGeoIPProvider struct {
	info *pkggeoip.GeoInfo
}

func (f *fakeGeoIPProvider) Name() string { return "fake-geoip" }

func (f *fakeGeoIPProvider) GetGeoInfo(ip net.IP) (*pkggeoip.GeoInfo, error) {
	return f.info, nil
}

func (f *fakeGeoIPProvider) UpdateDatabase() error { return nil }

func (f *fakeGeoIPProvider) Close() error { return nil }

func withFakeGeoIPProvider(t *testing.T, info *pkggeoip.GeoInfo) {
	t.Helper()
	previous := pkggeoip.CurrentProvider
	pkggeoip.CurrentProvider = &fakeGeoIPProvider{info: info}
	t.Cleanup(func() {
		pkggeoip.CurrentProvider = previous
	})
}

func geoipFloat(value float64) *float64 {
	return &value
}

func TestApplyGeoInfoFromIP(t *testing.T) {
	latitude := 31.2304
	longitude := 121.4737
	withFakeGeoIPProvider(t, &pkggeoip.GeoInfo{
		Name:      "Shanghai",
		Latitude:  geoipFloat(latitude),
		Longitude: geoipFloat(longitude),
	})

	node := &cpnode.OpenFlareNode{IP: "203.0.113.10"}
	ofgeoip.ApplyNodeGeoFromIP(context.Background(), node, node.IP)

	if node.GeoName != "Shanghai" {
		t.Fatalf("expected geo_name Shanghai, got %q", node.GeoName)
	}
	if node.GeoLatitude == nil || *node.GeoLatitude != latitude {
		t.Fatalf("unexpected geo_latitude: %+v", node.GeoLatitude)
	}
	if node.GeoLongitude == nil || *node.GeoLongitude != longitude {
		t.Fatalf("unexpected geo_longitude: %+v", node.GeoLongitude)
	}
}

func TestApplyGeoInfoFromIPSkipsInvalidIP(t *testing.T) {
	withFakeGeoIPProvider(t, &pkggeoip.GeoInfo{Name: "Should Not Apply"})

	node := &cpnode.OpenFlareNode{
		IP:           "203.0.113.10",
		GeoName:      "Existing",
		GeoLatitude:  geoipFloat(1),
		GeoLongitude: geoipFloat(2),
	}
	ofgeoip.ApplyNodeGeoFromIP(context.Background(), node, "not-an-ip")

	if node.GeoName != "" || node.GeoLatitude != nil || node.GeoLongitude != nil {
		t.Fatalf("expected geo fields to be cleared on invalid IP, got %+v", node)
	}
}

func TestApplyNodeRuntimeRespectsGeoManualOverride(t *testing.T) {
	withFakeGeoIPProvider(t, &pkggeoip.GeoInfo{
		Name:      "Shanghai",
		Latitude:  geoipFloat(31.2304),
		Longitude: geoipFloat(121.4737),
	})

	node := &cpnode.OpenFlareNode{
		GeoManualOverride: true,
		GeoName:           "Manual",
		GeoLatitude:       geoipFloat(10),
		GeoLongitude:      geoipFloat(20),
	}
	applyNodeRuntime(context.Background(), node, protocol.NodePayload{
		IP:      "203.0.113.10",
		Version: "1.0.0",
	}, true)

	if node.GeoName != "Manual" {
		t.Fatalf("expected manual geo_name to be preserved, got %q", node.GeoName)
	}
	if node.GeoLatitude == nil || *node.GeoLatitude != 10 {
		t.Fatalf("expected manual geo_latitude to be preserved, got %+v", node.GeoLatitude)
	}
}

func TestApplyNodeRuntimeSyncsTunnelIngressProbeCapability(t *testing.T) {
	node := &cpnode.OpenFlareNode{IP: "203.0.113.10"}
	applyNodeRuntime(context.Background(), node, protocol.NodePayload{
		IP:      "203.0.113.10",
		Version: "1.0.0",
		TunnelIngress: &protocol.TunnelIngressReport{
			ComputeSupported: true,
			ProbeSupported:   true,
			Port:             19944,
		},
	}, true)
	if !cpnode.HasCapability(node.CapabilitiesJSON, protocol.TunnelIngressProbeCapability) {
		t.Fatalf("expected probe capability to be recorded, got %s", node.CapabilitiesJSON)
	}

	applyNodeRuntime(context.Background(), node, protocol.NodePayload{
		IP:      "203.0.113.10",
		Version: "1.0.0",
		TunnelIngress: &protocol.TunnelIngressReport{
			ComputeSupported: true,
			ProbeSupported:   false,
			Port:             19944,
		},
	}, true)
	if cpnode.HasCapability(node.CapabilitiesJSON, protocol.TunnelIngressProbeCapability) {
		t.Fatalf("expected probe capability to be cleared when unsupported, got %s", node.CapabilitiesJSON)
	}
}

func TestResolveReportedNodeIP(t *testing.T) {
	cases := []struct {
		name     string
		reported string
		remote   string
		want     string
	}{
		{
			name:     "prefers valid public reported IP",
			reported: "82.22.26.203",
			remote:   "172.27.0.1:41234",
			want:     "82.22.26.203",
		},
		{
			name:     "falls back to public remote IP when reported is empty",
			reported: "",
			remote:   "138.2.50.10:41234",
			want:     "138.2.50.10",
		},
		{
			name:     "falls back to public remote IP when reported is private or 0.0.0.0",
			reported: "0.0.0.0",
			remote:   "8.8.8.8:443",
			want:     "8.8.8.8",
		},
		{
			name:     "never returns internal IP when both reported and remote are private",
			reported: "172.27.0.1",
			remote:   "172.27.0.1:41234",
			want:     "0.0.0.0",
		},
		{
			name:     "never returns internal IP when reported is empty and remote is private",
			reported: "",
			remote:   "172.27.0.1:41234",
			want:     "0.0.0.0",
		},
		{
			name:     "excludes CGNAT and reserved CIDRs",
			reported: "100.64.0.10",
			remote:   "198.18.0.1:80",
			want:     "0.0.0.0",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveReportedNodeIP(tc.reported, tc.remote); got != tc.want {
				t.Fatalf("resolveReportedNodeIP(%q, %q) = %q, want %q", tc.reported, tc.remote, got, tc.want)
			}
		})
	}
}

func TestApplyNodeRuntimeUpdatesEdgeConnections(t *testing.T) {
	node := &cpnode.OpenFlareNode{EdgeConnections: 15}

	// Omitted edge_connections preserves existing EdgeConnections.
	applyNodeRuntime(context.Background(), node, protocol.NodePayload{
		IP:      "203.0.113.10",
		Version: "1.0.0",
	}, true)
	if node.EdgeConnections != 15 {
		t.Fatalf("expected existing EdgeConnections 15 to be preserved, got %d", node.EdgeConnections)
	}

	// A valid connection count updates the field.
	applyNodeRuntime(context.Background(), node, protocol.NodePayload{
		IP:              "203.0.113.10",
		Version:         "1.0.0",
		EdgeConnections: new(int64(42)),
	}, true)
	if node.EdgeConnections != 42 {
		t.Fatalf("expected EdgeConnections 42, got %d", node.EdgeConnections)
	}

	// Negative connections clamp to 0.
	applyNodeRuntime(context.Background(), node, protocol.NodePayload{
		IP:              "203.0.113.10",
		Version:         "1.0.0",
		EdgeConnections: new(int64(-5)),
	}, true)
	if node.EdgeConnections != 0 {
		t.Fatalf("expected negative connections to clamp to 0, got %d", node.EdgeConnections)
	}
}
