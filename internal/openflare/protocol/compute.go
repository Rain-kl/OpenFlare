// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package protocol

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ComputeExecutorCapability opts a registered Edge into compute assignments.
const ComputeExecutorCapability = "compute_executor_v1"

// ComputeDirectCapability indicates that the standalone HTTPS listener is serving.
const ComputeDirectCapability = "compute_direct_v1"

// ComputeGrantTTL bounds grants issued to Edge.
const ComputeGrantTTL = 25 * time.Second

const directComputeKeyContext = "openflare:compute-direct:v1"

// ComputePreparationClaim starts a new executor attempt, fencing the previous one.
type ComputePreparationClaim struct {
	Revision        uint64  `json:"revision" binding:"required"`
	PreviousAttempt *uint64 `json:"previous_attempt" binding:"required"`
}

// ComputePreparationAttempt identifies the new attempt within the revision.
type ComputePreparationAttempt struct {
	Attempt uint64 `json:"attempt"`
}

// ComputeReadiness reports whether the claimed attempt can serve the deployment.
type ComputeReadiness struct {
	Revision uint64 `json:"revision" binding:"required"`
	Attempt  uint64 `json:"attempt" binding:"required"`
	Sequence uint64 `json:"sequence" binding:"required,max=9223372036854775807"`
	Ready    *bool  `json:"ready" binding:"required"`
}

// ComputeRemoteRoute pins certified execution paths to a published version.
type ComputeRemoteRoute struct {
	ProjectID       uint                  `json:"project_id"`
	DeploymentID    uint                  `json:"deployment_id"`
	ReleaseSequence uint64                `json:"release_sequence"`
	Replicas        []ComputeReplicaPaths `json:"replicas"`
}

// ComputeReplicaPaths groups the direct and Tunnel paths to one executor.
type ComputeReplicaPaths struct {
	NodeID    uint          `json:"node_id"`
	BusyUntil int64         `json:"busy_until,omitempty"`
	Paths     []ComputePath `json:"paths"`
}

// ComputePath carries a short-lived grant for an HTTPS execution endpoint.
type ComputePath struct {
	URL         string `json:"url"`
	Grant       string `json:"grant"`
	ProbeGrant  string `json:"probe_grant"`
	ExpiresAt   int64  `json:"expires_at"`
	TunnelID    uint   `json:"tunnel_id,omitempty"`
	RelayID     uint   `json:"relay_id,omitempty"`
	RelaySecret string `json:"relay_secret,omitempty"`
}

// ComputeConnectivityProbe is a probe-only route to a registered Compute node.
type ComputeConnectivityProbe struct {
	NodeID uint          `json:"node_id"`
	Paths  []ComputePath `json:"paths"`
}

// ComputeConnectivitySample is a measurement taken by the selected Edge.
type ComputeConnectivitySample struct {
	TunnelID uint    `json:"tunnel_id,omitempty"`
	RelayID  uint    `json:"relay_id,omitempty"`
	Outcome  string  `json:"outcome"`
	RTTMs    float64 `json:"rtt_ms,omitempty"`
	HTTPCode uint16  `json:"http_code,omitempty"`
}

// ParseComputeEndpoint normalizes the HTTPS origin used by a Compute listener or Relay.
func ParseComputeEndpoint(raw string) (*url.URL, error) {
	const maxEndpointLength = 512
	endpoint, err := url.Parse(raw)
	if err != nil || len(raw) > maxEndpointLength || endpoint.Scheme != "https" || endpoint.Hostname() == "" ||
		endpoint.User != nil || endpoint.Opaque != "" || (endpoint.EscapedPath() != "" && endpoint.EscapedPath() != "/") ||
		endpoint.ForceQuery || endpoint.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, errors.New("invalid Compute HTTPS endpoint")
	}
	if port := endpoint.Port(); port != "" {
		value, err := strconv.ParseUint(port, 10, 16)
		if err != nil || value == 0 {
			return nil, errors.New("invalid Compute HTTPS endpoint port")
		}
	}
	endpoint.Path = ""
	return endpoint, nil
}

// DirectComputeSigningKey derives a per-node key, separate from the raw agent credential.
func DirectComputeSigningKey(token string) ed25519.PrivateKey {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte(directComputeKeyContext)) // hash.Hash.Write always succeeds
	return ed25519.NewKeyFromSeed(mac.Sum(nil))
}

// SignComputePath signs the call and readiness probe for the chosen transport.
func SignComputePath(path *ComputePath, key ed25519.PrivateKey, nodeID, deploymentID, edgeID uint) {
	audience, call, probe := nodeID, "of-compute-direct-v1", "of-compute-direct-probe-v1"
	if path.TunnelID != 0 {
		audience, call, probe = path.TunnelID, "of-compute-v1", "of-compute-probe-v1"
	}
	sign := func(purpose string) string {
		message := fmt.Sprintf("%s:%d:%d:%d:%d", purpose, audience, deploymentID, edgeID, path.ExpiresAt)
		return message + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(message)))
	}
	if deploymentID != 0 {
		path.Grant = sign(call)
	}
	path.ProbeGrant = sign(probe)
}
