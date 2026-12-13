// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRegisterNodeResponseHasOneToken(t *testing.T) {
	issued := RegisterNodeResponse{SchemaVersion: EdgeSchemaVersion, NodeID: "node-1", AccessToken: "issued"}
	wire, err := json.Marshal(issued)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), `"access_token"`) || !strings.Contains(string(wire), `"agent_token":"issued"`) {
		t.Fatal("registration must only expose the canonical token")
	}
	var decoded RegisterNodeResponse
	if err := json.Unmarshal(wire, &decoded); err != nil || decoded != issued {
		t.Fatalf("registration round trip failed: %v", err)
	}
}

func TestRegistrationRequestKeepsRetryCredentialOutOfTelemetry(t *testing.T) {
	request := RegisterNodeRequest{NodePayload: NodePayload{SchemaVersion: EdgeSchemaVersion, AccessLogBatches: []AccessLogBatch{}}, RegistrationKey: "private"}
	registration, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(registration), `"registration_key":"private"`) {
		t.Errorf("Marshal(registration) = %s, want retry credential", registration)
	}
	telemetry, err := json.Marshal(request.NodePayload)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(telemetry), "registration_key") || strings.Contains(string(telemetry), "private") {
		t.Errorf("Marshal(heartbeat) = %s, want no enrollment credential", telemetry)
	}
}
