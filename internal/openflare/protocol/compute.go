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

// EdgeMeshComputeCapability identifies Edge nodes that can carry Compute calls over the Edge mesh.
const EdgeMeshComputeCapability = "ofc-compute.v1"

// ComputeEdgeIngressCapability advertises support for Compute sessions on the Edge listener.
const ComputeEdgeIngressCapability = "compute-edge-ingress-v1"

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
	RegionID        uint                  `json:"region_id,omitempty"`
	LocalDeployment uint                  `json:"local_deployment_id,omitempty"`
}

// ComputeReplicaPaths groups the candidate paths to one executor.
type ComputeReplicaPaths struct {
	NodeID       uint          `json:"node_id"`
	BusyUntil    int64         `json:"busy_until,omitempty"`
	Paths        []ComputePath `json:"paths"`
	DeploymentID uint          `json:"deployment_id,omitempty"`
}

// ComputePath carries a short-lived grant and metadata for a single execution transport.
type ComputePath struct {
	Kind           string           `json:"kind"`
	Priority       int              `json:"priority,omitempty"`
	NodeID         uint             `json:"node_id,omitempty"`
	URL            string           `json:"url,omitempty"`
	SocketPath     string           `json:"socket_path,omitempty"`
	Grant          string           `json:"grant,omitempty"`
	ProbeGrant     string           `json:"probe_grant"`
	ExpiresAt      int64            `json:"expires_at"`
	RelayID        uint             `json:"relay_id,omitempty"`
	RelaySecret    string           `json:"relay_secret,omitempty"`
	MeshPeers      []string         `json:"ofc_peers,omitempty"`
	MeshPeerRTTMs  map[string]int64 `json:"ofc_peer_rtt_ms,omitempty"`
	MeshKey        string           `json:"ofc_key,omitempty"`
	MeshReadyUntil int64            `json:"ofc_ready_until,omitempty"`
}

// ComputeConnectivityProbe is a probe-only route to a registered Compute node.
type ComputeConnectivityProbe struct {
	NodeID uint          `json:"node_id"`
	Paths  []ComputePath `json:"paths"`
}

// ComputeConnectivitySample is a measurement taken by the selected Edge.
type ComputeConnectivitySample struct {
	PathKind       string  `json:"path_kind,omitempty"`
	RelayID        uint    `json:"relay_id,omitempty"`
	Outcome        string  `json:"outcome"`
	DiagnosticCode string  `json:"diagnostic_code,omitempty"`
	Detail         string  `json:"detail,omitempty"`
	RTTMs          float64 `json:"rtt_ms,omitempty"`
	HTTPCode       uint16  `json:"http_code,omitempty"`
}

// ComputePathObservationReport carries a batched probe or live invocation observation reported by an Edge node.
type ComputePathObservationReport struct {
	ComputeNodeID  uint    `json:"compute_node_id"`
	PathKind       string  `json:"path_kind"`
	RelayID        uint    `json:"relay_id,omitempty"`
	Source         string  `json:"source,omitempty"`
	Outcome        string  `json:"outcome"`
	DiagnosticCode string  `json:"diagnostic_code,omitempty"`
	RTTMs          float64 `json:"rtt_ms,omitempty"`
	HTTPCode       uint16  `json:"http_code,omitempty"`
	Detail         string  `json:"detail,omitempty"`
	ObservedAtUnix int64   `json:"observed_at_unix,omitempty"`
}

// ComputeConnectedRelayReport reports an active Compute-to-Relay Noise session on a Compute heartbeat.
type ComputeConnectedRelayReport struct {
	RelayID       uint   `json:"relay_id"`
	ServiceName   string `json:"service_name"`
	Transport     string `json:"transport,omitempty"`
	State         string `json:"state,omitempty"`
	RTTMs         int64  `json:"rtt_ms,omitempty"`
	ActiveStreams int64  `json:"active_streams,omitempty"`
	LastError     string `json:"last_error,omitempty"`
}

// ComputeRelayAttachmentGrant authorizes openflare-compute to establish a Noise session with a Relay.
type ComputeRelayAttachmentGrant struct {
	RelayID        uint   `json:"relay_id"`
	RelayPublicID  string `json:"relay_public_id,omitempty"`
	RelayName      string `json:"relay_name,omitempty"`
	ServiceName    string `json:"service_name"`
	Transport      string `json:"transport"`
	Token          string `json:"token"`
	NoisePublicKey string `json:"noise_public_key,omitempty"`
	PublicAddr     string `json:"public_addr"`
	TransportPort  int    `json:"transport_port"`
	ExpiresAtUnix  int64  `json:"expires_at_unix"`
	Verified       bool   `json:"verified,omitempty"`
	RTTMs          int64  `json:"rtt_ms,omitempty"`
}

// ComputeOnboardingDirective instructs openflare-compute to attach to its selected Relay pool.
type ComputeOnboardingDirective struct {
	NodeID          uint                          `json:"node_id"`
	RelayRequired   bool                          `json:"relay_required"`
	RelayReason     string                        `json:"relay_reason,omitempty"`
	MaxRelayPaths   int                           `json:"max_relay_paths,omitempty"`
	CandidateRelays []TunnelRelayCandidate        `json:"candidate_relays,omitempty"`
	Attachments     []ComputeRelayAttachmentGrant `json:"attachments,omitempty"`
}

// ComputeRelayNegotiateRequest submits probed healthy Relays from openflare-compute.
type ComputeRelayNegotiateRequest struct {
	Desired []TunnelDesiredAttachment `json:"desired"`
}

// ComputeRelayNegotiateResponse returns issued Noise attachment grants for openflare-compute.
type ComputeRelayNegotiateResponse struct {
	LeaseTTLSeconds int64                         `json:"lease_ttl_seconds"`
	Attachments     []ComputeRelayAttachmentGrant `json:"attachments"`
}

// ParseComputeEndpoint normalizes the HTTP(S) origin used by a Compute listener or Relay.
func ParseComputeEndpoint(raw string) (*url.URL, error) {
	const maxEndpointLength = 512
	endpoint, err := url.Parse(raw)
	if err != nil || len(raw) > maxEndpointLength || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Hostname() == "" ||
		endpoint.User != nil || endpoint.Opaque != "" || (endpoint.EscapedPath() != "" && endpoint.EscapedPath() != "/") ||
		endpoint.ForceQuery || endpoint.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, errors.New("invalid Compute HTTP(S) endpoint")
	}
	if port := endpoint.Port(); port != "" {
		value, err := strconv.ParseUint(port, 10, 16)
		if err != nil || value == 0 {
			return nil, errors.New("invalid Compute HTTP(S) endpoint port")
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

// DirectComputePublicKey returns the base64url-encoded Ed25519 verifying key derived from a node token.
func DirectComputePublicKey(token string) string {
	key := DirectComputeSigningKey(token)
	pub, _ := key.Public().(ed25519.PublicKey)
	return base64.RawURLEncoding.EncodeToString(pub)
}

// SignComputePath signs the call and readiness probe grants for the target Compute node.
func SignComputePath(path *ComputePath, key ed25519.PrivateKey, nodeID, deploymentID, edgeID uint) {
	const (
		callPurpose  = "of-compute-direct-v1"
		probePurpose = "of-compute-direct-probe-v1"
	)
	sign := func(purpose string) string {
		message := fmt.Sprintf("%s:%d:%d:%d:%d", purpose, nodeID, deploymentID, edgeID, path.ExpiresAt)
		return message + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(message)))
	}
	if deploymentID != 0 {
		path.Grant = sign(callPurpose)
	}
	path.ProbeGrant = sign(probePurpose)
}
