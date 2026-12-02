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
	unmeasuredRTTPenaltyMs = 1e9
)

type computePathTarget struct {
	NodeID          uint
	HostFingerprint string
	InvokeSocket    string
	SigningKey      ed25519.PrivateKey
}

// BuildComputeRouting compiles a heartbeat from main-region targets for Edges without rolling support.
func BuildComputeRouting(ctx context.Context, edge *model.OpenFlareNode) ([]model.ComputeRelease, []protocol.ComputeRemoteRoute, []protocol.ComputeConnectivityProbe, error) {
	return buildRouting(ctx, edge, false)
}

// BuildRollingComputeRouting includes the regional targets and replica-specific versions understood by newer Edges.
func BuildRollingComputeRouting(ctx context.Context, edge *model.OpenFlareNode) ([]model.ComputeRelease, []protocol.ComputeRemoteRoute, []protocol.ComputeConnectivityProbe, error) {
	return buildRouting(ctx, edge, true)
}

func buildRouting(ctx context.Context, edge *model.OpenFlareNode, rolling bool) ([]model.ComputeRelease, []protocol.ComputeRemoteRoute, []protocol.ComputeConnectivityProbe, error) {
	now := time.Now().UTC()
	active, replicas, err := repository.ListComputeRouting(ctx, edge.OwnerUserID, now, rolling)
	if err != nil {
		return nil, nil, nil, err
	}
	routes, err := buildComputeRoutes(ctx, edge, replicas, now)
	if err != nil {
		return nil, nil, nil, err
	}
	probes, err := buildComputeEdgeProbes(ctx, edge, now)
	if err != nil {
		logger.ErrorF(ctx, "describe compute probes for edge %s: %v", edge.NodeID, err)
	}
	return active, routes, probes, nil
}

func buildComputeRoutes(ctx context.Context, edge *model.OpenFlareNode, releases []repository.ReadyComputeReplica, now time.Time) ([]protocol.ComputeRemoteRoute, error) {
	if len(releases) == 0 {
		return []protocol.ComputeRemoteRoute{}, nil
	}
	peersByHost, err := computeMeshPeers(ctx, edge, releases, now)
	if err != nil {
		logger.ErrorF(ctx, "locate Edge mesh Compute peers for Edge %s: %v", edge.NodeID, err)
	}
	attachmentsByNode := make(map[uint][]repository.ComputeEdgeSession)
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
			route.LocalDeployment = release.DeploymentID
			continue
		}
		target := computePathTarget{
			NodeID:          release.NodeID,
			HostFingerprint: strings.TrimSpace(release.HostFingerprint),
			InvokeSocket:    strings.TrimSpace(release.InvokeSocket),
			SigningKey:      signingKeyForToken(release.NodeToken),
		}
		paths := computeUnixPath(edge, target, release.DeploymentID, now)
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

func addComputeAttachmentPaths(paths []protocol.ComputePath, edge *model.OpenFlareNode, release repository.ReadyComputeReplica, key ed25519.PrivateKey, attachments []repository.ComputeEdgeSession, now time.Time) []protocol.ComputePath {
	if len(attachments) == 0 || len(key) == 0 {
		return paths
	}
	expires := min(release.ReadyUntil.Unix(), now.Add(protocol.ComputeGrantTTL).Unix())
	var peers []string
	peerRTTMs := make(map[string]int64, len(attachments))
	for _, attachment := range attachments {
		if attachment.EdgeNodePublicID == edge.NodeID {
			local := protocol.ComputePath{Kind: model.ComputePathKindEdgeIngress, Priority: model.ComputePathPriorityEdgeIngress, NodeID: release.NodeID,
				ExpiresAt: min(expires, attachment.LeaseExpiresAt.Unix())}
			protocol.SignComputePath(&local, key, release.NodeID, release.DeploymentID, edge.ID)
			local.ProbeGrant = "" // The attachment's own health probe already checks this endpoint.
			paths = append(paths, local)
		} else {
			peers = append(peers, attachment.EdgeNodePublicID)
			if attachment.RTTMs > 0 {
				peerRTTMs[attachment.EdgeNodePublicID] = attachment.RTTMs
			}
		}
	}
	if len(peers) > 0 && edge.OFCPeerPort != 0 && edge.HasCapability(protocol.EdgeMeshComputeCapability) {
		for i := range paths {
			if paths[i].Kind == model.ComputePathKindEdgeMesh {
				// A peer exporting a colocated socket has no additional network hop.
				for _, peer := range paths[i].MeshPeers {
					delete(peerRTTMs, peer)
				}
				paths[i].MeshPeerRTTMs = peerRTTMs
				paths[i].MeshPeers = slices.Compact(slices.Sorted(slices.Values(append(paths[i].MeshPeers, peers...))))
				return paths
			}
		}
		remote := protocol.ComputePath{Kind: model.ComputePathKindEdgeMesh, NodeID: release.NodeID, MeshPeers: peers, MeshPeerRTTMs: peerRTTMs, ExpiresAt: expires}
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
	return release.NodeType == model.OpenFlareComputeNodeType && strings.TrimSpace(release.InvokeSocket) != "" && strings.TrimSpace(release.HostFingerprint) != ""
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

func buildComputeEdgeProbes(ctx context.Context, edge *model.OpenFlareNode, now time.Time) ([]protocol.ComputeConnectivityProbe, error) {
	nodes, err := repository.ListOpenFlareNodes(ctx)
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
		if item.NodeType != model.OpenFlareComputeNodeType {
			continue
		}
		target := computePathTargetFromNode(&item)
		paths := computeUnixPath(edge, target, 0, now)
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
	target := computePathTargetFromNode(executor)
	paths := computeUnixPath(edge, target, 0, now)
	return &protocol.ComputeConnectivityProbe{
		NodeID: executor.ID,
		Paths:  paths,
	}, nil
}

func computeUnixPath(edge *model.OpenFlareNode, target computePathTarget, deploymentID uint, now time.Time) []protocol.ComputePath {
	if target.NodeID == 0 || len(target.SigningKey) == 0 || target.InvokeSocket == "" || target.HostFingerprint == "" || strings.TrimSpace(edge.HostFingerprint) != target.HostFingerprint {
		return nil
	}
	path := protocol.ComputePath{
		Kind: model.ComputePathKindLocalUnix, Priority: model.ComputePathPriorityLocalUnix,
		NodeID: target.NodeID, SocketPath: target.InvokeSocket, ExpiresAt: now.Add(protocol.ComputeGrantTTL).Unix(),
	}
	protocol.SignComputePath(&path, target.SigningKey, target.NodeID, deploymentID, edge.ID)
	return []protocol.ComputePath{path}
}

func computePathTargetFromNode(node *model.OpenFlareNode) computePathTarget {
	return computePathTarget{
		NodeID:          node.ID,
		HostFingerprint: strings.TrimSpace(node.HostFingerprint),
		InvokeSocket:    strings.TrimSpace(node.ComputeInvokeSocket),
		SigningKey:      signingKeyForToken(node.AccessToken),
	}
}

func signingKeyForToken(token string) ed25519.PrivateKey {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	return protocol.DirectComputeSigningKey(token)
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
