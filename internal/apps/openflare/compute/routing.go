// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package compute

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	baseDirectAndUnixPathCap = 2
	unmeasuredRTTPenaltyMs   = 1e9
)

type computeObsKey struct {
	EdgeNodeID    uint
	ComputeNodeID uint
	PathKind      string
	RelayID       uint
}

type computePathTarget struct {
	Mode                model.ComputeConnectionMode
	NodeID              uint
	HostFingerprint     string
	InvokeSocket        string
	DirectURL           string
	HasDirectCapability bool
	AutomaticIngress    bool
	SigningKey          ed25519.PrivateKey
}

// BuildComputeRouting compiles a heartbeat from one published release snapshot
// and the reporting Edge's recent observations.
func BuildComputeRouting(ctx context.Context, edge *model.OpenFlareNode) ([]model.ComputeRelease, []protocol.ComputeRemoteRoute, []protocol.ComputeConnectivityProbe, error) {
	return buildRouting(ctx, edge, false)
}

// BuildRollingComputeRouting includes the replica-specific versions understood by newer Edges.
func BuildRollingComputeRouting(ctx context.Context, edge *model.OpenFlareNode) ([]model.ComputeRelease, []protocol.ComputeRemoteRoute, []protocol.ComputeConnectivityProbe, error) {
	return buildRouting(ctx, edge, true)
}

func buildRouting(ctx context.Context, edge *model.OpenFlareNode, rolling bool) ([]model.ComputeRelease, []protocol.ComputeRemoteRoute, []protocol.ComputeConnectivityProbe, error) {
	now := time.Now().UTC()
	active, replicas, err := repository.ListComputeRoutingSnapshot(ctx, edge.OwnerUserID, now)
	if err != nil {
		return nil, nil, nil, err
	}
	if rolling {
		regional, running, err := repository.ListRollingComputeRouting(ctx, edge.OwnerUserID, now)
		if err != nil {
			return nil, nil, nil, err
		}
		main := make(map[uint]bool)
		for _, target := range regional {
			if target.RegionID == 0 {
				main[target.ProjectID] = true
			}
		}
		active = append(slices.DeleteFunc(active, func(release model.ComputeRelease) bool { return main[release.ProjectID] }), regional...)
		replicas = append(slices.DeleteFunc(replicas, func(replica repository.ReadyComputeReplica) bool { return main[replica.ProjectID] }), running...)
	}
	observations, err := loadComputeObservationMap(ctx, edge.ID, now)
	if err != nil {
		return nil, nil, nil, err
	}
	routes, err := buildComputeRoutes(ctx, edge, replicas, observations, now)
	if err != nil {
		return nil, nil, nil, err
	}
	probes, err := buildComputeEdgeProbes(ctx, edge, observations, now)
	if err != nil {
		logger.ErrorF(ctx, "describe compute probes for edge %s: %v", edge.NodeID, err)
	}
	return active, routes, probes, nil
}

func buildComputeRoutes(ctx context.Context, edge *model.OpenFlareNode, releases []repository.ReadyComputeReplica, obsMap map[computeObsKey]model.ComputePathObservation, now time.Time) ([]protocol.ComputeRemoteRoute, error) {
	if len(releases) == 0 {
		return []protocol.ComputeRemoteRoute{}, nil
	}
	relsByCompute, err := loadVerifiedComputeRelaysByNode(ctx, now, true)
	if err != nil {
		return nil, err
	}
	peersByHost, err := computeMeshPeers(ctx, edge, releases, now)
	if err != nil {
		logger.ErrorF(ctx, "locate Edge mesh Compute peers for Edge %s: %v", edge.NodeID, err)
	}
	attachmentsByNode := make(map[uint][]repository.VerifiedComputeRelayAttachment)
	if edge.HasCapability(protocol.ComputeEdgeIngressCapability) {
		attachments, err := repository.ListComputeEdgeAttachments(ctx, edge.OwnerUserID, 0, now, now.Add(-onlineNodeWindow))
		if err != nil {
			return nil, err
		}
		for _, attached := range attachments {
			attachmentsByNode[attached.ComputeNodeID] = append(attachmentsByNode[attached.ComputeNodeID], attached)
		}
	}

	type routeKey struct{ project, region uint }
	routesByProject := make(map[routeKey]*protocol.ComputeRemoteRoute)
	for _, release := range releases {
		key := routeKey{release.ProjectID, release.RegionID}
		if routesByProject[key] == nil {
			deploymentID := release.DeploymentID
			if release.TargetDeploymentID != 0 {
				deploymentID = release.TargetDeploymentID
			}
			routesByProject[key] = &protocol.ComputeRemoteRoute{ProjectID: release.ProjectID,
				RegionID: release.RegionID, DeploymentID: deploymentID, ReleaseSequence: release.ReleaseSequence}
		}
		route := routesByProject[key]
		if release.NodeID == edge.ID {
			if release.TargetDeploymentID != 0 {
				route.LocalDeployment = release.DeploymentID
			}
			continue
		}
		target := computePathTarget{
			Mode:                release.ConnectionMode,
			NodeID:              release.NodeID,
			HostFingerprint:     strings.TrimSpace(release.HostFingerprint),
			InvokeSocket:        strings.TrimSpace(release.InvokeSocket),
			DirectURL:           model.EffectiveComputeDirectURL(release.DirectURL, release.AdvertisedDirectURL),
			HasDirectCapability: jsonCapabilitiesContain(release.Capabilities, protocol.ComputeDirectCapability),
			AutomaticIngress:    jsonCapabilitiesContain(release.Capabilities, protocol.ComputeEdgeIngressCapability),
			SigningKey:          signingKeyForToken(release.NodeToken),
		}
		paths := buildComputePathsForEdge(edge, target, release.DeploymentID, relsByCompute[release.NodeID], obsMap, now, true)
		if peers, eligible := peersByHost[target.HostFingerprint]; eligible {
			paths = addComputeMeshPaths(paths, edge.ID, release, target.SigningKey, peers, now)
		}
		paths = addComputeAttachmentPaths(paths, edge, release, target.SigningKey, attachmentsByNode[release.NodeID], now)
		if len(paths) == 0 {
			continue
		}
		route.Replicas = append(route.Replicas, protocol.ComputeReplicaPaths{
			NodeID:       release.NodeID,
			BusyUntil:    computeBusyUntilUnix(release.LoadSampleAt, release.Capacity, now),
			Paths:        paths,
			DeploymentID: release.DeploymentID,
		})
	}

	out := make([]protocol.ComputeRemoteRoute, 0, len(routesByProject))
	for _, route := range routesByProject {
		if len(route.Replicas) > 0 || route.LocalDeployment != 0 {
			out = append(out, *route)
		}
	}
	slices.SortFunc(out, func(a, b protocol.ComputeRemoteRoute) int {
		if order := cmp.Compare(a.ProjectID, b.ProjectID); order != 0 {
			return order
		}
		return cmp.Compare(a.RegionID, b.RegionID)
	})
	return out, nil
}

func addComputeAttachmentPaths(paths []protocol.ComputePath, edge *model.OpenFlareNode, release repository.ReadyComputeReplica, key ed25519.PrivateKey, attachments []repository.VerifiedComputeRelayAttachment, now time.Time) []protocol.ComputePath {
	if len(attachments) == 0 || len(key) == 0 {
		return paths
	}
	expires := min(release.ReadyUntil.Unix(), now.Add(protocol.ComputeGrantTTL).Unix())
	var peers []string
	for _, attachment := range attachments {
		if attachment.EdgeNodeID == edge.NodeID {
			local := protocol.ComputePath{Kind: model.ComputePathKindEdgeIngress, Priority: model.ComputePathPriorityEdgeIngress, NodeID: release.NodeID,
				ExpiresAt: min(expires, attachment.LeaseExpiresAt.Unix())}
			protocol.SignComputePath(&local, key, release.NodeID, release.DeploymentID, edge.ID)
			local.ProbeGrant = "" // The attachment's own health probe already checks this endpoint.
			paths = append(paths, local)
		} else {
			peers = append(peers, attachment.EdgeNodeID)
		}
	}
	if len(peers) > 0 && edge.OFCPeerPort != 0 && edge.HasCapability(protocol.EdgeMeshComputeCapability) {
		for i := range paths {
			if paths[i].Kind == model.ComputePathKindEdgeMesh {
				paths[i].MeshPeers = slices.Compact(slices.Sorted(slices.Values(append(paths[i].MeshPeers, peers...))))
				return paths
			}
		}
		remote := protocol.ComputePath{Kind: model.ComputePathKindEdgeMesh, NodeID: release.NodeID, MeshPeers: peers, ExpiresAt: expires}
		protocol.SignComputePath(&remote, key, release.NodeID, release.DeploymentID, edge.ID)
		remote.ProbeGrant = ""
		paths = append(paths, remote)
	}
	return paths
}

func addComputeMeshPaths(paths []protocol.ComputePath, edgeID uint, release repository.ReadyComputeReplica, key ed25519.PrivateKey, peers []string, now time.Time) []protocol.ComputePath {
	if !canAttachComputeViaMesh(release) || len(key) == 0 || release.ReadyUntil.Unix() <= now.Unix()+1 {
		return paths
	}
	for i := range paths {
		if paths[i].Kind == model.ComputePathKindLocalUnix {
			paths[i].MeshKey = protocol.DirectComputePublicKey(release.NodeToken)
			paths[i].MeshReadyUntil = release.ReadyUntil.Unix()
		}
	}
	if len(peers) == 0 {
		return paths
	}
	path := protocol.ComputePath{
		Kind:      model.ComputePathKindEdgeMesh,
		NodeID:    release.NodeID,
		MeshPeers: peers,
		ExpiresAt: min(release.ReadyUntil.Unix(), now.Add(protocol.ComputeGrantTTL).Unix()),
	}
	protocol.SignComputePath(&path, key, release.NodeID, release.DeploymentID, edgeID)
	path.ProbeGrant = "" // QUIC reachability and deployment readiness are tracked separately.
	return append(paths, path)
}

func canAttachComputeViaMesh(release repository.ReadyComputeReplica) bool {
	return release.NodeType == model.OpenFlareComputeNodeType && (release.ConnectionMode.AllowsPath(model.ComputePathKindLocalUnix) ||
		jsonCapabilitiesContain(release.Capabilities, protocol.ComputeEdgeIngressCapability)) &&
		strings.TrimSpace(release.InvokeSocket) != "" && strings.TrimSpace(release.HostFingerprint) != ""
}

func computeMeshPeers(ctx context.Context, edge *model.OpenFlareNode, releases []repository.ReadyComputeReplica, now time.Time) (map[string][]string, error) {
	if edge == nil || edge.OFCPeerPort == 0 || !edge.HasCapability(protocol.EdgeMeshComputeCapability) {
		return nil, nil
	}
	hosts := make(map[string][]string)
	for _, release := range releases {
		if canAttachComputeViaMesh(release) {
			hosts[strings.TrimSpace(release.HostFingerprint)] = nil
		}
	}
	edges, err := repository.ListComputeMeshEdges(ctx, edge.OwnerUserID, slices.Sorted(maps.Keys(hosts)), now.Add(-onlineNodeWindow))
	if err != nil {
		return nil, err
	}
	for i := range edges {
		peer := &edges[i]
		if peer.NodeID != edge.NodeID && peer.HasCapability(protocol.EdgeMeshComputeCapability) {
			hosts[peer.HostFingerprint] = append(hosts[peer.HostFingerprint], peer.NodeID)
		}
	}
	return hosts, nil
}

func buildComputeEdgeProbes(ctx context.Context, edge *model.OpenFlareNode, obsMap map[computeObsKey]model.ComputePathObservation, now time.Time) ([]protocol.ComputeConnectivityProbe, error) {
	nodes, err := repository.ListOpenFlareNodes(ctx)
	if err != nil {
		return nil, err
	}
	relsByCompute, err := loadVerifiedComputeRelaysByNode(ctx, now, false)
	if err != nil {
		return nil, err
	}

	probes := make([]protocol.ComputeConnectivityProbe, 0)
	for i := range nodes {
		item := nodes[i]
		if item.OwnerUserID != edge.OwnerUserID || item.ID == edge.ID || item.IsQuarantined() ||
			item.LastSeenAt == nil || now.Sub(*item.LastSeenAt) > onlineNodeWindow {
			continue
		}
		if item.NodeType != model.OpenFlareComputeNodeType && item.EffectiveComputeDirectURL() == "" {
			continue
		}
		target := computePathTargetFromNode(&item)
		paths := buildComputePathsForEdge(edge, target, 0, relsByCompute[item.ID], obsMap, now, false)
		if len(paths) == 0 {
			continue
		}
		probes = append(probes, protocol.ComputeConnectivityProbe{
			NodeID: item.ID,
			Paths:  paths,
		})
	}
	sort.Slice(probes, func(i, j int) bool { return probes[i].NodeID < probes[j].NodeID })
	return probes, nil
}

// BuildComputeConnectivityProbe signs instance-level probe paths from an Edge node to a Compute executor.
func BuildComputeConnectivityProbe(ctx context.Context, edge, executor *model.OpenFlareNode) (*protocol.ComputeConnectivityProbe, error) {
	if edge == nil || executor == nil || edge.OwnerUserID != executor.OwnerUserID {
		return &protocol.ComputeConnectivityProbe{}, nil
	}
	now := time.Now().UTC()
	relsByCompute, err := loadVerifiedComputeRelaysByNode(ctx, now, false)
	if err != nil {
		return nil, err
	}
	obsMap, err := loadComputeObservationMap(ctx, edge.ID, now)
	if err != nil {
		return nil, err
	}
	target := computePathTargetFromNode(executor)
	paths := buildComputePathsForEdge(edge, target, 0, relsByCompute[executor.ID], obsMap, now, false)
	return &protocol.ComputeConnectivityProbe{
		NodeID: executor.ID,
		Paths:  paths,
	}, nil
}

func buildComputePathsForEdge(
	edge *model.OpenFlareNode,
	target computePathTarget,
	deploymentID uint,
	relayAttachments []repository.VerifiedComputeRelayAttachment,
	obsMap map[computeObsKey]model.ComputePathObservation,
	now time.Time,
	liveOnly bool,
) []protocol.ComputePath {
	if target.NodeID == 0 || len(target.SigningKey) == 0 {
		return nil
	}
	if !target.Mode.AllowsPath(model.ComputePathKindRelay) {
		relayAttachments = nil
	}
	var edgeID uint
	var edgeHost string
	if edge != nil {
		edgeID = edge.ID
		edgeHost = strings.TrimSpace(edge.HostFingerprint)
	}
	expiry := now.Add(protocol.ComputeGrantTTL).Unix()
	paths := make([]protocol.ComputePath, 0, baseDirectAndUnixPathCap+len(relayAttachments))

	// Priority 1 (highest): same-host Unix domain socket when both Edge and Compute share the host fingerprint.
	if (target.AutomaticIngress || target.Mode.AllowsPath(model.ComputePathKindLocalUnix)) && edgeHost != "" && edgeHost == target.HostFingerprint && target.InvokeSocket != "" {
		path := protocol.ComputePath{
			Kind:       model.ComputePathKindLocalUnix,
			Priority:   model.ComputePathPriorityLocalUnix,
			NodeID:     target.NodeID,
			SocketPath: target.InvokeSocket,
			ExpiresAt:  expiry,
		}
		protocol.SignComputePath(&path, target.SigningKey, target.NodeID, deploymentID, edgeID)
		paths = append(paths, path)
	}

	// Priority 2: public direct HTTPS endpoint.
	if !target.AutomaticIngress && target.Mode.AllowsPath(model.ComputePathKindDirect) && target.DirectURL != "" && (!liveOnly || target.HasDirectCapability) {
		if endpoint, err := protocol.ParseComputeEndpoint(target.DirectURL); err == nil {
			path := protocol.ComputePath{
				Kind:      model.ComputePathKindDirect,
				Priority:  model.ComputePathPriorityDirect,
				NodeID:    target.NodeID,
				URL:       endpoint.String(),
				ExpiresAt: expiry,
			}
			protocol.SignComputePath(&path, target.SigningKey, target.NodeID, deploymentID, edgeID)
			paths = append(paths, path)
		}
	}

	// Priority 3 (fallback): direct Compute-to-Relay Noise sessions.
	for _, att := range relayAttachments {
		if liveOnly && !att.RelayVerified {
			continue
		}
		gateway := protocol.RelayGatewayEndpoint(att.GatewayAddr, att.PublicAddr, att.GatewayPort, att.GatewayTLS)
		if gateway == nil {
			continue
		}
		path := protocol.ComputePath{
			Kind:        model.ComputePathKindRelay,
			Priority:    model.ComputePathPriorityRelay,
			NodeID:      target.NodeID,
			URL:         gateway.String(),
			ExpiresAt:   expiry,
			RelayID:     att.RelayID,
			RelaySecret: att.GatewaySecret,
		}
		protocol.SignComputePath(&path, target.SigningKey, target.NodeID, deploymentID, edgeID)
		paths = append(paths, path)
	}

	sortComputePaths(paths, obsMap, edgeID, target.NodeID, now)
	return paths
}

func sortComputePaths(
	paths []protocol.ComputePath,
	obsMap map[computeObsKey]model.ComputePathObservation,
	edgeID, computeNodeID uint,
	now time.Time,
) {
	slices.SortStableFunc(paths, func(a, b protocol.ComputePath) int {
		obsA, hasA := obsMap[computeObsKey{EdgeNodeID: edgeID, ComputeNodeID: computeNodeID, PathKind: a.Kind, RelayID: a.RelayID}]
		obsB, hasB := obsMap[computeObsKey{EdgeNodeID: edgeID, ComputeNodeID: computeNodeID, PathKind: b.Kind, RelayID: b.RelayID}]
		failA := hasA && now.Sub(obsA.ObservedAt) <= model.ComputeObservationFreshWindow && obsA.DiagnosticCode != model.ComputeDiagnosticOK
		failB := hasB && now.Sub(obsB.ObservedAt) <= model.ComputeObservationFreshWindow && obsB.DiagnosticCode != model.ComputeDiagnosticOK
		if failA != failB {
			if failA {
				return 1
			}
			return -1
		}
		if order := cmp.Compare(model.ComputePathPriority(a.Kind), model.ComputePathPriority(b.Kind)); order != 0 {
			return order
		}
		rttA := observedSortRTT(obsA, hasA, now)
		rttB := observedSortRTT(obsB, hasB, now)
		if order := cmp.Compare(rttA, rttB); order != 0 {
			return order
		}
		return cmp.Compare(a.RelayID, b.RelayID)
	})
}

func observedSortRTT(obs model.ComputePathObservation, ok bool, now time.Time) float64 {
	if !ok || now.Sub(obs.ObservedAt) > model.ComputeObservationStaleWindow || obs.DiagnosticCode != model.ComputeDiagnosticOK || obs.RTTMs <= 0 {
		return unmeasuredRTTPenaltyMs
	}
	return obs.RTTMs
}

func computePathTargetFromNode(node *model.OpenFlareNode) computePathTarget {
	return computePathTarget{
		Mode:                node.ComputeConnectionMode,
		NodeID:              node.ID,
		HostFingerprint:     strings.TrimSpace(node.HostFingerprint),
		InvokeSocket:        strings.TrimSpace(node.ComputeInvokeSocket),
		DirectURL:           strings.TrimSpace(node.EffectiveComputeDirectURL()),
		HasDirectCapability: node.HasCapability(protocol.ComputeDirectCapability),
		AutomaticIngress:    node.HasCapability(protocol.ComputeEdgeIngressCapability),
		SigningKey:          signingKeyForToken(node.AccessToken),
	}
}

func loadVerifiedComputeRelaysByNode(ctx context.Context, now time.Time, requireVerified bool) (map[uint][]repository.VerifiedComputeRelayAttachment, error) {
	attachments, err := repository.ListVerifiedComputeRelayAttachments(ctx, now, now.Add(-onlineNodeWindow), requireVerified)
	if err != nil {
		return nil, err
	}
	grouped := make(map[uint][]repository.VerifiedComputeRelayAttachment)
	for _, att := range attachments {
		grouped[att.ComputeNodeID] = append(grouped[att.ComputeNodeID], att)
	}
	return grouped, nil
}

func loadComputeObservationMap(ctx context.Context, edgeID uint, now time.Time) (map[computeObsKey]model.ComputePathObservation, error) {
	rows, err := repository.ListRecentComputePathObservations(ctx, edgeID, now.Add(-model.ComputeObservationStaleWindow))
	if err != nil {
		return nil, err
	}
	out := make(map[computeObsKey]model.ComputePathObservation, len(rows))
	for _, row := range rows {
		key := computeObsKey{
			EdgeNodeID:    row.EdgeNodeID,
			ComputeNodeID: row.ComputeNodeID,
			PathKind:      row.PathKind,
			RelayID:       row.RelayID,
		}
		if _, exists := out[key]; !exists {
			out[key] = row
		}
	}
	return out, nil
}

func signingKeyForToken(token string) ed25519.PrivateKey {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	return protocol.DirectComputeSigningKey(token)
}

func jsonCapabilitiesContain(raw, target string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	var caps []string
	return json.Unmarshal([]byte(raw), &caps) == nil && slices.Contains(caps, target)
}

func computeBusyUntilUnix(sampleAt *time.Time, rawCapacity string, now time.Time) int64 {
	if sampleAt == nil || sampleAt.IsZero() || now.Sub(*sampleAt) >= model.ComputeCapacityMaxAge {
		return 0
	}
	var sample model.ComputeCapacity
	if err := json.Unmarshal([]byte(rawCapacity), &sample); err != nil {
		return 0
	}
	if sample.FreeInvocationSlots == 0 {
		return now.Add(model.ComputeCapacityMaxAge).Unix()
	}
	return 0
}
