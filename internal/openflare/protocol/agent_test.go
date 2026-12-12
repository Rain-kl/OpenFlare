// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

import (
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
				"NodeID":      "node_id",
				"Name":        "name",
				"EdgeStatus":  "edge_status",
				"EdgeMessage": "edge_message",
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

func TestNodePayloadRequestIDCompatibility(t *testing.T) {
	t.Parallel()
	const current = "000000000000000000000000000000ab"
	const wire = `{"access_logs":[{"request_id":"000000000000000000000000000000ab"}],"buffered":[{"access_logs":[{"path":"/old"}]}]}`
	var payload NodePayload
	if err := json.Unmarshal([]byte(wire), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.AccessLogs) != 1 || payload.AccessLogs[0].RequestID != current {
		t.Fatalf("lost request identity: %+v", payload.AccessLogs)
	}
	if len(payload.Buffered) != 1 || len(payload.Buffered[0].AccessLogs) != 1 {
		t.Fatalf("lost legacy access log: %+v", payload.Buffered)
	}
	legacy := payload.Buffered[0].AccessLogs[0]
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

func TestNodePayloadDetectionEvents(t *testing.T) {
	t.Parallel()
	const wire = `{"access_logs":[{"request_id":"123456789abcdef0123456789abcdef0","waf":{"action":"blocked"},"detections":{"events":[{"event_id":"00000000000000000000000000000001","flow_id":7,"reason":"block"},{"event_id":"00000000000000000000000000000002","flow_id":8,"rule_id":9,"rule_level":"observe"}],"truncated":true}},{"path":"/legacy"}]}`
	var payload NodePayload
	if err := json.Unmarshal([]byte(wire), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.AccessLogs) != 2 || payload.AccessLogs[1].Detections != nil {
		t.Fatalf("unexpected logs: %+v", payload.AccessLogs)
	}
	record := payload.AccessLogs[0]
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
		NodeID:       "node-1",
		Name:         "edge-a",
		EdgeStatus:   EdgeStatusHealthy,
		HealthEvents: []NodeHealthEvent{},
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded NodePayload
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if decoded.NodeID != payload.NodeID || decoded.Name != payload.Name {
		t.Fatalf("round trip mismatch: %+v", decoded)
	}
}
