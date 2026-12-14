// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func TestSignComputePathIssuesProbeGrantOnlyForLocalUnix(t *testing.T) {
	key := DirectComputeSigningKey("compute-probe-token")
	const (
		nodeID       = 7
		deploymentID = 11
		edgeID       = 3
		expiresAt    = int64(1767225600)
	)

	verifyGrant := func(t *testing.T, grant, purpose string, deployment uint) {
		t.Helper()
		message, signature, found := strings.Cut(grant, ".")
		if !found {
			t.Fatalf("grant %q carries no signature", grant)
		}
		if want := fmt.Sprintf("%s:%d:%d:%d:%d", purpose, nodeID, deployment, edgeID, expiresAt); message != want {
			t.Fatalf("grant message = %q, want %q", message, want)
		}
		raw, err := base64.RawURLEncoding.DecodeString(signature)
		if err != nil {
			t.Fatalf("decode grant signature %q: %v", signature, err)
		}
		if !ed25519.Verify(key.Public().(ed25519.PublicKey), []byte(message), raw) {
			t.Fatalf("grant %q does not verify", grant)
		}
	}

	cases := []struct {
		name         string
		kind         string
		deploymentID uint
		call         bool
		probe        bool
	}{
		{name: "local unix call", kind: ComputePathLocalUnix, deploymentID: deploymentID, call: true, probe: true},
		// A connectivity probe signs no call grant but still needs the readiness grant.
		{name: "local unix probe", kind: ComputePathLocalUnix, probe: true},
		{name: "edge ingress", kind: "edge_ingress", deploymentID: deploymentID, call: true},
		{name: "edge mesh", kind: "ofc", deploymentID: deploymentID, call: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := ComputePath{Kind: tc.kind, ExpiresAt: expiresAt}
			SignComputePath(&path, key, nodeID, tc.deploymentID, edgeID)
			if tc.call {
				verifyGrant(t, path.Grant, "of-compute-direct-v1", tc.deploymentID)
			} else if path.Grant != "" {
				t.Fatalf("call grant = %q, want none", path.Grant)
			}
			if tc.probe {
				verifyGrant(t, path.ProbeGrant, "of-compute-direct-probe-v1", tc.deploymentID)
			} else if path.ProbeGrant != "" {
				t.Fatalf("probe grant = %q, want none", path.ProbeGrant)
			}
		})
	}
}

func TestEncodeComputePublicKeyMatchesTokenDerivation(t *testing.T) {
	const token = "compute-key-token"
	encoded := EncodeComputePublicKey(DirectComputeSigningKey(token))
	if want := DirectComputePublicKey(token); encoded != want {
		t.Fatalf("EncodeComputePublicKey = %q, want %q", encoded, want)
	}
}
