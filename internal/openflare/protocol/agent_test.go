// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"testing"
)

func TestAgentProtocolJSONTags(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		value    any
		expected map[string]string
	}{
		{
			name:  "NodePayload",
			value: NodePayload{},
			expected: map[string]string{
				"SchemaVersion":    "schema_version",
				"AccessLogBatches": "access_log_batches",
				"Name":             "name",
				"EdgeStatus":       "edge_status",
				"EdgeMessage":      "edge_message",
			},
		},
		{
			name:  "AgentSettings",
			value: AgentSettings{},
			expected: map[string]string{
				"HeartbeatInterval": "heartbeat_interval",
				"RestartEdgeNow":    "restart_edge_now",
			},
		},
		{
			name:  "WSMessage",
			value: WSMessage{},
			expected: map[string]string{
				"Type":    "type",
				"Payload": "payload,omitempty",
			},
		},
		{
			name:  "RegisterNodeResponse",
			value: RegisterNodeResponse{},
			expected: map[string]string{
				"NodeID":      "node_id",
				"AccessToken": "agent_token",
			},
		},
		{
			name:  "PagesProjectLatestHashResponse",
			value: PagesProjectLatestHashResponse{},
			expected: map[string]string{
				"ProjectID":    "project_id",
				"DeploymentID": "deployment_id",
				"Hash":         "hash",
				"PackageSize":  "package_size",
				"FileCount":    "file_count",
				"TotalSize":    "total_size",
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			typ := reflect.TypeOf(tc.value)
			for field, wantTag := range tc.expected {
				structField, ok := typ.FieldByName(field)
				if !ok {
					t.Fatalf("field %q not found on %s", field, tc.name)
				}
				gotTag := structField.Tag.Get("json")
				if gotTag != wantTag {
					t.Fatalf("field %q json tag = %q, want %q", field, gotTag, wantTag)
				}
			}
		})
	}
}

func TestAccessBatchPreservesFrozenRowsWithoutRequestIDs(t *testing.T) {
	t.Parallel()
	const current = "000000000000000000000000000000ab"
	const wire = `{"logs":[{"request_id":"000000000000000000000000000000ab"},{"path":"/old"}]}`
	var payload AccessLogBatch
	if err := json.Unmarshal([]byte(wire), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Logs) != 2 || payload.Logs[0].RequestID != current {
		t.Fatalf("lost request identity: %+v", payload.Logs)
	}
	legacy := payload.Logs[1]
	encoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["request_id"]; ok || legacy.Path != "/old" {
		t.Fatalf("unexpected legacy replay: %s", encoded)
	}
}

func TestAccessBatchMarkerTokens(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"logs":[
		{"http_method":"GET","detail_state":"collected"},
		{"http_method":"P\u004fST","detail_state":"not\u005fobserved"},
		{"http_method":"APP\/READ","detail_state":"unknown"},
		{"http_method":null,"detail_state":{"value":"disabled"}},
		{"http_method":"012345678901234567890123456789012345678901234567890123456789123","detail_state":"disabled"}
	]}`)
	var batch AccessLogBatch
	if err := json.Unmarshal(raw, &batch); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	if batch.Digest != hex.EncodeToString(digest[:]) {
		t.Fatal("normalizing markers changed the frozen receipt identity")
	}
	want := []struct {
		method HTTPMethod
		detail DetailCapture
	}{{"GET", DetailCollected}, {"POST", DetailNotObserved}, {"OTHER", ""}, {"", ""}, {"", DetailDisabled}}
	if len(batch.Logs) != len(want) {
		t.Fatalf("got %d rows, want %d", len(batch.Logs), len(want))
	}
	for i, w := range want {
		if got := batch.Logs[i]; got.HTTPMethod != w.method || got.DetailState != w.detail {
			t.Errorf("row %d: method=%q detail=%q, want %q/%q", i, got.HTTPMethod, got.DetailState, w.method, w.detail)
		}
	}
}

func TestAccessBatchSiteMatchFollowsTheRequest(t *testing.T) {
	t.Parallel()
	const wire = `{"logs":[{"host":"same.test","site_match":{"route_id":4,"release_sequence":11,"payload_checksum":"new"}},{"host":"same.test","site_match":{"route_id":3,"release_sequence":10,"payload_checksum":"old"}},{"host":"same.test"}]}`
	var payload AccessLogBatch
	if err := json.Unmarshal([]byte(wire), &payload); err != nil {
		t.Fatal(err)
	}
	current := payload.Logs[0].SiteMatch
	buffered := payload.Logs[1:]
	if current == nil || current.RouteID != 4 || current.ReleaseSequence != 11 || current.PayloadChecksum != "new" {
		t.Fatalf("lost current site match: %+v", current)
	}
	older := buffered[0].SiteMatch
	if older == nil || older.RouteID != 3 || older.ReleaseSequence != 10 || older.PayloadChecksum != "old" || buffered[1].SiteMatch != nil {
		t.Fatalf("mixed releases for the same host: %+v", buffered)
	}
}

func TestAccessBatchPreservesClientAndTransportPeer(t *testing.T) {
	t.Parallel()
	const wire = `{"logs":[{"remote_addr":"192.0.2.1","peer_addr":"2001:db8::1","forwarded_client_ip":true},{"remote_addr":"192.0.2.1"}]}`
	var payload AccessLogBatch
	if err := json.Unmarshal([]byte(wire), &payload); err != nil {
		t.Fatal(err)
	}
	forwarded, legacy := payload.Logs[0], payload.Logs[1]
	if forwarded.RemoteAddr != "192.0.2.1" || forwarded.PeerAddr != "2001:db8::1" || !forwarded.ForwardedClientIP {
		t.Fatalf("lost proxy provenance: %+v", forwarded)
	}
	if legacy.PeerAddr != "" || legacy.ForwardedClientIP {
		t.Fatalf("legacy report assigned a peer: %+v", legacy)
	}
}

func TestAccessBatchDetectionEvents(t *testing.T) {
	t.Parallel()
	const wire = `{"logs":[{"request_id":"123456789abcdef0123456789abcdef0","waf":{"action":"blocked"},"detections":{"events":[{"event_id":"00000000000000000000000000000001","flow_id":7,"reason":"block"},{"event_id":"00000000000000000000000000000002","flow_id":8,"rule_id":9,"rule_level":"observe"}],"truncated":true}},{"path":"/legacy"}]}`
	var payload AccessLogBatch
	if err := json.Unmarshal([]byte(wire), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Logs) != 2 || payload.Logs[1].Detections != nil {
		t.Fatalf("unexpected logs: %+v", payload.Logs)
	}
	record := payload.Logs[0]
	batch := record.Detections
	if record.WAF == nil || record.WAF.Action != "blocked" || batch == nil || !batch.Truncated || len(batch.Events) != 2 {
		t.Fatalf("lost primary action or event batch: %+v", record)
	}
	first, second := batch.Events[0], batch.Events[1]
	if first.RuleID != nil || second.RuleID == nil || *second.RuleID != 9 || second.RuleLevel != "observe" || first.EventID == second.EventID || first.EventID == "" {
		t.Fatalf("unexpected evidence: %+v", batch)
	}
}

func TestNodePayloadJSONRoundTrip(t *testing.T) {
	t.Parallel()

	payload := NodePayload{
		SchemaVersion:    EdgeSchemaVersion,
		AccessLogBatches: []AccessLogBatch{},
		Name:             "edge-a",
		EdgeStatus:       EdgeStatusHealthy,
		HealthEvents:     []NodeHealthEvent{},
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded NodePayload
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if decoded.SchemaVersion != payload.SchemaVersion || decoded.AccessLogBatches == nil || decoded.Name != payload.Name {
		t.Fatalf("round trip mismatch: %+v", decoded)
	}
}
