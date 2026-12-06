// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import "testing"

func TestCollectHeartbeatChangesTracksGeoFields(t *testing.T) {
	lat, lon := 31.2304, 121.4737
	before := RuntimeState{
		IP:      "10.0.0.1",
		GeoName: "Old Region",
	}
	after := RuntimeState{
		IP:           "203.0.113.10",
		GeoName:      "New Region",
		GeoLatitude:  &lat,
		GeoLongitude: &lon,
	}

	changes := collectHeartbeatChanges(before, after)
	if changes["ip"] != after.IP {
		t.Fatalf("expected ip change, got %+v", changes)
	}
	if changes["geo_name"] != after.GeoName {
		t.Fatalf("expected geo_name change, got %+v", changes)
	}
	if changes["geo_latitude"] != after.GeoLatitude {
		t.Fatalf("expected geo_latitude change, got %+v", changes)
	}
	if changes["geo_longitude"] != after.GeoLongitude {
		t.Fatalf("expected geo_longitude change, got %+v", changes)
	}
}

func TestCollectHeartbeatChangesTracksOpenrestyConnections(t *testing.T) {
	before := RuntimeState{OpenrestyConnections: 10}
	after := RuntimeState{OpenrestyConnections: 25}

	changes := collectHeartbeatChanges(before, after)
	if changes["openresty_connections"] != int64(25) {
		t.Fatalf("expected openresty_connections change to 25, got %+v", changes)
	}
}
