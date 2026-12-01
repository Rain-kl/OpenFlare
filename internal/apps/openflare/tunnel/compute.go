// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"gorm.io/gorm"
)

const maxComputeRelayPaths = 5

func applyComputeTunnelTransport(tun *model.Tunnel) {
	if tun.ComputeNodeID != nil {
		tun.PreferredTransport = model.TunnelTransportNoise
		tun.FallbackTransportsJSON = `["noise"]`
		tun.MaxConnectors = 1
	}
}

func validateComputeTunnelUpdate(tun *model.Tunnel, nodeID *uint) error {
	if nodeID != nil && (tun.ComputeNodeID == nil || *nodeID != *tun.ComputeNodeID) {
		return newConflictError(errComputeTunnelImmutable)
	}
	return nil
}

func prepareComputeTunnel(ctx context.Context, nodeID *uint) (string, error) {
	if nodeID == nil {
		return "", nil
	}
	if *nodeID == 0 {
		return "", newValidationError(errComputeTunnelNode)
	}
	node, err := repository.GetOpenFlareNodeByID(ctx, *nodeID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", newValidationError(errComputeTunnelNode)
	}
	if err != nil {
		return "", err
	}
	if node.NodeType != model.OpenFlareComputeNodeType || node.IsQuarantined() {
		return "", newValidationError(errComputeTunnelNode)
	}
	var seed [ed25519.SeedSize]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(seed[:]), nil
}

func computeSigningKey(tun *model.Tunnel) (ed25519.PrivateKey, error) {
	seed, err := base64.RawURLEncoding.DecodeString(tun.ComputeCallSeed)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid compute tunnel signing seed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func computePublicKey(tun *model.Tunnel) (string, error) {
	key, err := computeSigningKey(tun)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey)), nil
}

func parseComputeGatewayURL(raw string) (*url.URL, error) {
	endpoint, err := protocol.ParseComputeEndpoint(raw)
	if err != nil {
		return nil, newValidationError(errComputeGatewayURL)
	}
	return endpoint, nil
}

func normalizeComputeGatewayURL(input *string, previous string) (string, error) {
	if input == nil {
		return previous, nil
	}
	value := strings.TrimSpace(*input)
	if value == "" {
		return "", nil
	}
	endpoint, err := parseComputeGatewayURL(value)
	if err != nil {
		return "", err
	}
	return endpoint.String(), nil
}

func computeRelayEligible(ctx context.Context, relay *model.TunnelRelay, tun *model.Tunnel) bool {
	return relay.ComputeGatewayURL != "" && relay.HasCapability(protocol.ComputeIngressCapability) && !relay.Draining && !relay.IsQuarantined() &&
		(tun.PoolID == 0 || relay.PoolID == tun.PoolID) && relay.NoisePublicKey != "" && relay.TransportPort > 0 &&
		slices.Contains(decodeJSONStringSlice(ctx, relay.SupportedTransportsJSON), model.TunnelTransportNoise)
}

func computeServiceName(tun *model.Tunnel, sessionToken string) string {
	digest := sha256.Sum256([]byte(sessionToken))
	return fmt.Sprintf("compute_t%d_r%d_%x", tun.ID, tun.ConfigRevision, digest[:12])
}

func computeAttachmentCurrent(tun *model.Tunnel, att *model.TunnelAttachment) bool {
	return att.SessionToken != "" && att.ServiceName == computeServiceName(tun, att.SessionToken)
}

// BuildComputeConnectivityProbe signs instance-level probes through the same
// direct and verified Tunnel routes used for application traffic.
func BuildComputeConnectivityProbe(ctx context.Context, edge, executor *model.OpenFlareNode) (*protocol.ComputeConnectivityProbe, error) {
	ctx = db.WithPrimaryReads(ctx)
	now := time.Now().UTC()
	target := repository.ReadyComputeReplica{
		NodeID: executor.ID, NodeToken: executor.AccessToken, Capabilities: executor.CapabilitiesJSON,
		DirectURL: executor.ComputeDirectURL, ReadyUntil: now.Add(protocol.ComputeGrantTTL),
	}
	probe := &protocol.ComputeConnectivityProbe{NodeID: executor.ID, Paths: buildDirectComputePath(edge.ID, target, now)}
	active, tunnels, relays, err := verifiedComputePaths(ctx, now)
	if err != nil {
		return nil, err
	}
	for id, tun := range tunnels {
		if *tun.ComputeNodeID != executor.ID || len(active[id]) == 0 {
			continue
		}
		key, err := computeSigningKey(&tun)
		if err != nil {
			return nil, err
		}
		target.TunnelID = id
		probe.Paths = append(probe.Paths, buildTunnelComputePaths(edge, target, active[id], relays, key, now)...)
		break
	}
	return probe, nil
}

// BuildComputeRoutes signs only live fixed-version paths for an authenticated public Edge.
func BuildComputeRoutes(ctx context.Context, edge *model.OpenFlareNode) ([]protocol.ComputeRemoteRoute, error) {
	routes := make([]protocol.ComputeRemoteRoute, 0)
	if edge == nil || edge.ID == 0 || edge.NodeType != "edge_node" || edge.IsQuarantined() {
		return routes, nil
	}
	ctx = db.WithPrimaryReads(ctx)
	now := time.Now().UTC()
	releases, err := repository.ListReadyComputeReplicas(ctx, now)
	if err != nil || len(releases) == 0 {
		return routes, err
	}
	var active map[uint][]model.TunnelAttachment
	var byTunnel map[uint]model.Tunnel
	var byRelay map[uint]model.TunnelRelay
	if slices.ContainsFunc(releases, func(replica repository.ReadyComputeReplica) bool { return replica.TunnelID != 0 }) {
		active, byTunnel, byRelay, err = verifiedComputePaths(ctx, now)
		if err != nil {
			return nil, err
		}
	}
	// Releases arrive grouped by project with the preferred executor first.
	for _, release := range releases {
		paths := buildDirectComputePath(edge.ID, release, now)
		if attachments := active[release.TunnelID]; len(attachments) != 0 {
			tun := byTunnel[release.TunnelID]
			key, err := computeSigningKey(&tun)
			if err != nil {
				return nil, err
			}
			paths = append(paths, buildTunnelComputePaths(edge, release, attachments, byRelay, key, now)...)
		}
		if len(paths) == 0 {
			continue
		}
		if len(routes) == 0 || routes[len(routes)-1].ProjectID != release.ProjectID {
			routes = append(routes, protocol.ComputeRemoteRoute{
				ProjectID: release.ProjectID, DeploymentID: release.DeploymentID, ReleaseSequence: release.ReleaseSequence,
			})
		}
		last := &routes[len(routes)-1]
		replica := protocol.ComputeReplicaPaths{NodeID: release.NodeID, Paths: paths}
		const loadMaxAge = 10 * time.Second
		if release.LoadSampleAt != nil {
			var capacity model.ComputeCapacity
			until := release.LoadSampleAt.Add(loadMaxAge)
			if until.After(now) && json.Unmarshal([]byte(release.Capacity), &capacity) == nil && capacity.Valid() && capacity.FreeInvocationSlots == 0 {
				replica.BusyUntil = until.Unix()
			}
		}
		last.Replicas = append(last.Replicas, replica)
	}
	return routes, nil
}

func buildDirectComputePath(edgeID uint, release repository.ReadyComputeReplica, now time.Time) []protocol.ComputePath {
	node := model.OpenFlareNode{CapabilitiesJSON: release.Capabilities}
	if release.DirectURL == "" || release.NodeToken == "" || !node.HasCapability(protocol.ComputeDirectCapability) {
		return nil
	}
	expiry := min(release.ReadyUntil.Unix(), now.Add(protocol.ComputeGrantTTL).Unix())
	if expiry <= now.Unix()+2 {
		return nil
	}
	path := protocol.ComputePath{URL: release.DirectURL, ExpiresAt: expiry}
	protocol.SignComputePath(&path, protocol.DirectComputeSigningKey(release.NodeToken), release.NodeID, release.DeploymentID, edgeID)
	return []protocol.ComputePath{path}
}

func verifiedComputePaths(ctx context.Context, now time.Time) (map[uint][]model.TunnelAttachment, map[uint]model.Tunnel, map[uint]model.TunnelRelay, error) {
	minSeenAt := now.Add(-resolveRelayOfflineWindow(ctx))
	attachments, err := repository.ListVerifiedComputeAttachments(ctx, now, minSeenAt)
	if err != nil || len(attachments) == 0 {
		return nil, nil, nil, err
	}
	relays, err := repository.ListTunnelRelays(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	tunnels, err := repository.ListTunnels(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	byTunnel := make(map[uint]model.Tunnel)
	for _, tun := range tunnels {
		if tun.ComputeNodeID != nil && tun.Enabled && !tun.IsQuarantined() {
			byTunnel[tun.ID] = tun
		}
	}
	byRelay := filterOnlineTunnelRelays(relays, now, now.Sub(minSeenAt))
	for id, relay := range byRelay {
		if _, err := parseComputeGatewayURL(relay.ComputeGatewayURL); err != nil {
			delete(byRelay, id)
		}
	}
	active := make(map[uint][]model.TunnelAttachment)
	for _, att := range attachments {
		tun, found := byTunnel[att.TunnelID]
		relay, online := byRelay[att.RelayID]
		if found && online && computeRelayEligible(ctx, &relay, &tun) && computeAttachmentCurrent(&tun, &att) {
			active[att.TunnelID] = append(active[att.TunnelID], att)
		}
	}
	return active, byTunnel, byRelay, nil
}

func buildTunnelComputePaths(edge *model.OpenFlareNode, release repository.ReadyComputeReplica, attachments []model.TunnelAttachment,
	relays map[uint]model.TunnelRelay, key ed25519.PrivateKey, now time.Time,
) []protocol.ComputePath {
	paths := make([]protocol.ComputePath, 0, min(len(attachments), maxComputeRelayPaths))
	seen := make(map[uint]bool)
	// Prefer a co-located Gateway while preserving Connector RTT ordering within each group.
	for _, colocated := range []bool{true, false} {
		for _, attachment := range attachments {
			relay := relays[attachment.RelayID]
			if (relay.ColocatedEdgeNodeID != "" && relay.ColocatedEdgeNodeID == edge.NodeID) != colocated || seen[attachment.RelayID] {
				continue
			}
			expiry := min(release.ReadyUntil.Unix(), attachment.LeaseExpiresAt.Unix(), now.Add(protocol.ComputeGrantTTL).Unix())
			if expiry <= now.Unix()+2 || relay.GatewaySecret == "" {
				continue
			}
			path := protocol.ComputePath{
				URL: relay.ComputeGatewayURL, ExpiresAt: expiry,
				TunnelID: release.TunnelID, RelayID: relay.ID, RelaySecret: relay.GatewaySecret,
			}
			protocol.SignComputePath(&path, key, release.NodeID, release.DeploymentID, edge.ID)
			paths = append(paths, path)
			seen[attachment.RelayID] = true
			if len(paths) == maxComputeRelayPaths {
				return paths
			}
		}
	}
	return paths
}
