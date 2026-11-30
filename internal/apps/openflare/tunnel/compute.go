// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package tunnel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	db "github.com/Rain-kl/Wavelet/internal/infra/persistence"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"gorm.io/gorm"
)

const (
	computeGrantTTL      = 25 * time.Second
	maxComputeRelayPaths = 5
)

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
	endpoint, err := url.Parse(raw)
	if err != nil || len(raw) > 512 || endpoint.Scheme != "https" || endpoint.Hostname() == "" ||
		endpoint.User != nil || endpoint.Opaque != "" || (endpoint.EscapedPath() != "" && endpoint.EscapedPath() != "/") ||
		endpoint.ForceQuery || endpoint.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, newValidationError(errComputeGatewayURL)
	}
	if port := endpoint.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > maxTCPUDPPort {
			return nil, newValidationError(errComputeGatewayURL)
		}
	}
	endpoint.Path = ""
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

// BuildComputeRoutes signs only live fixed-version paths for an authenticated public Edge.
func BuildComputeRoutes(ctx context.Context, edge *model.OpenFlareNode) ([]protocol.ComputeRemoteRoute, error) {
	routes := make([]protocol.ComputeRemoteRoute, 0)
	if edge == nil || edge.ID == 0 || edge.NodeType != "edge_node" || edge.IsQuarantined() {
		return routes, nil
	}
	ctx = db.WithPrimaryReads(ctx)
	now := time.Now().UTC()
	releases, err := repository.ListReadyRemoteComputeReleases(ctx, now)
	if err != nil || len(releases) == 0 {
		return routes, err
	}
	active, byTunnel, byRelay, err := verifiedComputePaths(ctx, now)
	if err != nil {
		return nil, err
	}
	// Releases arrive grouped by project with the preferred executor first.
	for _, release := range releases {
		paths := active[release.TunnelID]
		if len(paths) == 0 {
			continue
		}
		tun := byTunnel[release.TunnelID]
		key, err := computeSigningKey(&tun)
		if err != nil {
			return nil, err
		}
		route := buildComputeRoute(edge, release, paths, byRelay, key, now)
		if len(route.Relays) == 0 {
			continue
		}
		if len(routes) == 0 || routes[len(routes)-1].ProjectID != route.ProjectID {
			routes = append(routes, route)
		} else {
			last := &routes[len(routes)-1]
			last.Alternates = append(last.Alternates, protocol.ComputeReplicaPaths{TunnelID: route.TunnelID, Relays: route.Relays})
		}
	}
	return routes, nil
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

func buildComputeRoute(edge *model.OpenFlareNode, release repository.ReadyRemoteComputeRelease, paths []model.TunnelAttachment,
	relays map[uint]model.TunnelRelay, key ed25519.PrivateKey, now time.Time,
) protocol.ComputeRemoteRoute {
	route := protocol.ComputeRemoteRoute{
		ProjectID: release.ProjectID, DeploymentID: release.DeploymentID,
		ReleaseSequence: release.ReleaseSequence, TunnelID: release.TunnelID,
	}
	seen := make(map[uint]bool)
	// Prefer a co-located Gateway while preserving Connector RTT ordering within each group.
	for _, colocated := range []bool{true, false} {
		for _, path := range paths {
			relay := relays[path.RelayID]
			if (relay.ColocatedEdgeNodeID != "" && relay.ColocatedEdgeNodeID == edge.NodeID) != colocated || seen[path.RelayID] {
				continue
			}
			expiry := min(release.ReadyUntil.Unix(), path.LeaseExpiresAt.Unix(), now.Add(computeGrantTTL).Unix())
			if expiry <= now.Unix()+2 || relay.GatewaySecret == "" {
				continue
			}
			message := fmt.Sprintf("of-compute-v1:%d:%d:%d:%d", release.TunnelID, release.DeploymentID, edge.ID, expiry)
			signature := ed25519.Sign(key, []byte(message))
			probe := fmt.Sprintf("of-compute-probe-v1:%d:%d:%d:%d", release.TunnelID, release.DeploymentID, edge.ID, expiry)
			probeSignature := ed25519.Sign(key, []byte(probe))
			route.Relays = append(route.Relays, protocol.ComputeRelayPath{
				RelayID: relay.ID, GatewayURL: relay.ComputeGatewayURL, GatewaySecret: relay.GatewaySecret,
				Grant: message + "." + base64.RawURLEncoding.EncodeToString(signature), ExpiresAt: expiry,
				ProbeGrant: probe + "." + base64.RawURLEncoding.EncodeToString(probeSignature),
			})
			seen[path.RelayID] = true
			if len(route.Relays) == maxComputeRelayPaths {
				return route
			}
		}
	}
	return route
}
