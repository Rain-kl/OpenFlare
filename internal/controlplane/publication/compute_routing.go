// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package publication compiles authoritative control-plane configuration payloads delivered to nodes.
package publication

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

	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	pathKindLocalUnix       = "local_unix"
	pathKindEdgeMesh        = "ofc"
	pathKindEdgeIngress     = "edge_ingress"
	pathPriorityLocalUnix   = 1
	pathPriorityEdgeIngress = 3
	meshReadyHorizonSeconds = 1
)

type projectRegionKey struct {
	project uint
	region  uint
}

type readyReplicaCandidate struct {
	replica          cpcompute.ServingReplica
	executor         cpnode.ExecutorCandidate
	targetDeployment uint
	releaseSequence  uint64
}

// BuildComputeRouting compiles main-region Compute releases, routes, and probes for Edge nodes without rolling support.
func BuildComputeRouting(
	ctx context.Context,
	edge cpnode.EdgeRoutingContext,
) ([]cpcompute.Release, []protocol.ComputeRemoteRoute, []protocol.ComputeConnectivityProbe, error) {
	return buildComputeRouting(ctx, edge, false)
}

// BuildRollingComputeRouting compiles regional Compute releases, per-replica routes, and probes for rolling Edges.
func BuildRollingComputeRouting(
	ctx context.Context,
	edge cpnode.EdgeRoutingContext,
) ([]cpcompute.Release, []protocol.ComputeRemoteRoute, []protocol.ComputeConnectivityProbe, error) {
	return buildComputeRouting(ctx, edge, true)
}

func buildComputeRouting(
	ctx context.Context,
	edge cpnode.EdgeRoutingContext,
	rolling bool,
) ([]cpcompute.Release, []protocol.ComputeRemoteRoute, []protocol.ComputeConnectivityProbe, error) {
	now := time.Now().UTC()
	releases := []cpcompute.Release{}
	routes := []protocol.ComputeRemoteRoute{}
	if edge.OwnerUserID != 0 {
		err := db.WithinReadSnapshot(ctx, func(txCtx context.Context) error {
			var candidates []readyReplicaCandidate
			var err error
			releases, candidates, err = assembleRoutingInputs(txCtx, edge.OwnerUserID, now, rolling)
			if err != nil {
				return err
			}
			routes, err = buildComputeRoutes(txCtx, edge, candidates, now)
			return err
		})
		if err != nil {
			return nil, nil, nil, err
		}
	}
	probes, err := buildComputeEdgeProbes(ctx, edge, now)
	if err != nil {
		logger.ErrorF(ctx, "describe compute probes for edge %s: %v", edge.NodeID, err)
	}
	return releases, routes, probes, nil
}

func assembleRoutingInputs(
	ctx context.Context,
	ownerID uint64,
	now time.Time,
	rolling bool,
) ([]cpcompute.Release, []readyReplicaCandidate, error) {
	snap, err := cpcompute.ListRoutingSnapshot(ctx, ownerID, now, rolling)
	if err != nil {
		return nil, nil, err
	}
	if len(snap.Targets) == 0 {
		return []cpcompute.Release{}, nil, nil
	}

	releases := make([]cpcompute.Release, 0, len(snap.Targets))
	targetByKey := make(map[projectRegionKey]cpcompute.TargetRelease, len(snap.Targets))
	projectIDs := make([]uint, 0, len(snap.Targets))
	seenProjects := make(map[uint]struct{}, len(snap.Targets))

	for _, target := range snap.Targets {
		releases = append(releases, cpcompute.Release{
			ProjectID:       target.ProjectID,
			DeploymentID:    target.DeploymentID,
			ReleaseSequence: target.Revision,
			RegionID:        target.RegionID,
			Rolling:         rolling,
		})
		targetByKey[projectRegionKey{project: target.ProjectID, region: target.RegionID}] = target
		if _, seen := seenProjects[target.ProjectID]; !seen {
			seenProjects[target.ProjectID] = struct{}{}
			projectIDs = append(projectIDs, target.ProjectID)
		}
	}

	bindings, err := cpsite.ListEnabledComputeBindings(ctx, projectIDs)
	if err != nil {
		return nil, nil, err
	}
	boundKeys := make(map[projectRegionKey]struct{}, len(bindings))
	for _, b := range bindings {
		boundKeys[projectRegionKey{project: b.ProjectID, region: b.RegionID}] = struct{}{}
	}

	nodeIDs := make(map[uint]struct{})
	for _, replica := range snap.Replicas {
		if _, bound := boundKeys[projectRegionKey{project: replica.ProjectID, region: replica.RegionID}]; bound {
			nodeIDs[replica.ExecutorNodeID] = struct{}{}
		}
	}
	executors, err := cpnode.ListEligibleComputeExecutors(ctx, ownerID, slices.Sorted(maps.Keys(nodeIDs)))
	if err != nil {
		return nil, nil, err
	}
	executorsByID := make(map[uint]cpnode.ExecutorCandidate, len(executors))
	for _, exec := range executors {
		executorsByID[exec.ID] = exec
	}

	candidates := make([]readyReplicaCandidate, 0, len(snap.Replicas))
	for _, replica := range snap.Replicas {
		key := projectRegionKey{project: replica.ProjectID, region: replica.RegionID}
		if _, bound := boundKeys[key]; !bound {
			continue
		}
		target, hasTarget := targetByKey[key]
		if !hasTarget || (!rolling && replica.DeploymentID != target.DeploymentID) {
			continue
		}
		exec, eligible := executorsByID[replica.ExecutorNodeID]
		if !eligible || exec.RegionID != target.RegionID {
			continue
		}
		candidates = append(candidates, readyReplicaCandidate{
			replica:          replica,
			executor:         exec,
			targetDeployment: target.DeploymentID,
			releaseSequence:  target.Revision,
		})
	}
	slices.SortFunc(candidates, func(a, b readyReplicaCandidate) int {
		if c := cmp.Compare(a.replica.ProjectID, b.replica.ProjectID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.replica.RegionID, b.replica.RegionID); c != 0 {
			return c
		}
		return cmp.Compare(a.executor.ID, b.executor.ID)
	})
	return releases, candidates, nil
}

func buildComputeRoutes(
	ctx context.Context,
	edge cpnode.EdgeRoutingContext,
	candidates []readyReplicaCandidate,
	now time.Time,
) ([]protocol.ComputeRemoteRoute, error) {
	if len(candidates) == 0 {
		return []protocol.ComputeRemoteRoute{}, nil
	}
	authByNode, err := loadCandidateAuth(ctx, candidates)
	if err != nil {
		return nil, err
	}
	peersByHost, err := computeMeshPeers(ctx, edge, candidates, now)
	if err != nil {
		logger.ErrorF(ctx, "locate Edge mesh Compute peers for Edge %s: %v", edge.NodeID, err)
	}
	attachmentsByNode, err := loadEdgeAttachmentsByNode(ctx, edge, now)
	if err != nil {
		return nil, err
	}

	routesByProject := make(map[projectRegionKey]*protocol.ComputeRemoteRoute)
	for _, cand := range candidates {
		key := projectRegionKey{project: cand.replica.ProjectID, region: cand.replica.RegionID}
		if routesByProject[key] == nil {
			deploymentID := cand.replica.DeploymentID
			if cand.targetDeployment != 0 {
				deploymentID = cand.targetDeployment
			}
			routesByProject[key] = &protocol.ComputeRemoteRoute{
				ProjectID:       cand.replica.ProjectID,
				RegionID:        cand.replica.RegionID,
				DeploymentID:    deploymentID,
				ReleaseSequence: cand.releaseSequence,
			}
		}
		route := routesByProject[key]
		if cand.executor.ID == edge.ID {
			route.LocalDeployment = cand.replica.DeploymentID
			continue
		}
		auth := authByNode[cand.executor.ID]
		paths := computeUnixPath(edge, cpnode.ProbeEndpoint{
			ID:              cand.executor.ID,
			OwnerUserID:     cand.executor.OwnerUserID,
			HostFingerprint: strings.TrimSpace(cand.executor.HostFingerprint),
			InvokeSocket:    strings.TrimSpace(cand.executor.InvokeSocket),
			SigningKey:      auth.SigningKey,
		}, cand.replica.DeploymentID, now)
		if peers, eligible := peersByHost[strings.TrimSpace(cand.executor.HostFingerprint)]; eligible {
			paths = addComputeMeshPaths(paths, edge.ID, cand, auth, peers, now)
		}
		paths = addComputeAttachmentPaths(paths, edge, cand, auth.SigningKey, attachmentsByNode[cand.executor.ID], now)
		if len(paths) == 0 {
			continue
		}
		route.Replicas = append(route.Replicas, protocol.ComputeReplicaPaths{
			NodeID:       cand.executor.ID,
			BusyUntil:    computeBusyUntilUnix(cand.executor.CapacityAt, cand.executor.CapacityJSON, now),
			Paths:        paths,
			DeploymentID: cand.replica.DeploymentID,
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

func loadCandidateAuth(ctx context.Context, candidates []readyReplicaCandidate) (map[uint]cpnode.DirectComputeAuth, error) {
	nodeIDSet := make(map[uint]struct{}, len(candidates))
	for _, cand := range candidates {
		nodeIDSet[cand.executor.ID] = struct{}{}
	}
	return cpnode.BatchDirectComputeAuth(ctx, slices.Sorted(maps.Keys(nodeIDSet)))
}

func loadEdgeAttachmentsByNode(ctx context.Context, edge cpnode.EdgeRoutingContext, now time.Time) (map[uint][]cpcompute.EdgeSession, error) {
	byNode := make(map[uint][]cpcompute.EdgeSession)
	if !edge.HasComputeEdgeIngress {
		return byNode, nil
	}
	attachments, err := cpcompute.ListEdgeAttachments(ctx, edge.OwnerUserID, 0, now, now.Add(-cpnode.OnlineNodeWindow))
	if err != nil {
		return nil, err
	}
	for _, attached := range attachments {
		byNode[attached.ComputeNodeID] = append(byNode[attached.ComputeNodeID], attached)
	}
	return byNode, nil
}

func addComputeAttachmentPaths(
	paths []protocol.ComputePath,
	edge cpnode.EdgeRoutingContext,
	cand readyReplicaCandidate,
	key ed25519.PrivateKey,
	attachments []cpcompute.EdgeSession,
	now time.Time,
) []protocol.ComputePath {
	if len(attachments) == 0 || len(key) == 0 {
		return paths
	}
	expires := min(cand.replica.ReadyUntil.Unix(), now.Add(protocol.ComputeGrantTTL).Unix())
	var peers []string
	peerRTTMs := make(map[string]int64, len(attachments))
	for _, attachment := range attachments {
		if attachment.EdgeNodePublicID == edge.NodeID {
			local := protocol.ComputePath{
				Kind:      pathKindEdgeIngress,
				Priority:  pathPriorityEdgeIngress,
				NodeID:    cand.executor.ID,
				ExpiresAt: min(expires, attachment.LeaseExpiresAt.Unix()),
			}
			protocol.SignComputePath(&local, key, cand.executor.ID, cand.replica.DeploymentID, edge.ID)
			local.ProbeGrant = "" // The attachment's own health probe already checks this endpoint.
			paths = append(paths, local)
		} else {
			peers = append(peers, attachment.EdgeNodePublicID)
			if attachment.RTTMs > 0 {
				peerRTTMs[attachment.EdgeNodePublicID] = attachment.RTTMs
			}
		}
	}
	if len(peers) == 0 || edge.OFCPeerPort == 0 || !edge.HasEdgeMeshCompute {
		return paths
	}
	for i := range paths {
		if paths[i].Kind == pathKindEdgeMesh {
			// A peer exporting a colocated socket has no additional network hop.
			for _, peer := range paths[i].MeshPeers {
				delete(peerRTTMs, peer)
			}
			paths[i].MeshPeerRTTMs = peerRTTMs
			paths[i].MeshPeers = slices.Compact(slices.Sorted(slices.Values(append(paths[i].MeshPeers, peers...))))
			return paths
		}
	}
	remote := protocol.ComputePath{
		Kind:          pathKindEdgeMesh,
		NodeID:        cand.executor.ID,
		MeshPeers:     peers,
		MeshPeerRTTMs: peerRTTMs,
		ExpiresAt:     expires,
	}
	protocol.SignComputePath(&remote, key, cand.executor.ID, cand.replica.DeploymentID, edge.ID)
	remote.ProbeGrant = ""
	return append(paths, remote)
}

func addComputeMeshPaths(
	paths []protocol.ComputePath,
	edgeID uint,
	cand readyReplicaCandidate,
	auth cpnode.DirectComputeAuth,
	peers []string,
	now time.Time,
) []protocol.ComputePath {
	if !canAttachComputeViaMesh(cand.executor) || len(auth.SigningKey) == 0 || cand.replica.ReadyUntil.Unix() <= now.Unix()+meshReadyHorizonSeconds {
		return paths
	}
	for i := range paths {
		if paths[i].Kind == pathKindLocalUnix {
			paths[i].MeshKey = auth.MeshPublicKey
			paths[i].MeshReadyUntil = cand.replica.ReadyUntil.Unix()
		}
	}
	if len(peers) == 0 {
		return paths
	}
	path := protocol.ComputePath{
		Kind:      pathKindEdgeMesh,
		NodeID:    cand.executor.ID,
		MeshPeers: peers,
		ExpiresAt: min(cand.replica.ReadyUntil.Unix(), now.Add(protocol.ComputeGrantTTL).Unix()),
	}
	protocol.SignComputePath(&path, auth.SigningKey, cand.executor.ID, cand.replica.DeploymentID, edgeID)
	path.ProbeGrant = "" // QUIC reachability and deployment readiness are tracked separately.
	return append(paths, path)
}

func canAttachComputeViaMesh(exec cpnode.ExecutorCandidate) bool {
	return exec.NodeType == cpnode.ComputeNodeType &&
		strings.TrimSpace(exec.InvokeSocket) != "" &&
		strings.TrimSpace(exec.HostFingerprint) != ""
}

func computeMeshPeers(
	ctx context.Context,
	edge cpnode.EdgeRoutingContext,
	candidates []readyReplicaCandidate,
	now time.Time,
) (map[string][]string, error) {
	if edge.ID == 0 || edge.OFCPeerPort == 0 || !edge.HasEdgeMeshCompute {
		return nil, nil
	}
	hosts := make(map[string][]string)
	for _, cand := range candidates {
		if canAttachComputeViaMesh(cand.executor) {
			hosts[strings.TrimSpace(cand.executor.HostFingerprint)] = nil
		}
	}
	edges, err := cpnode.ListComputeMeshEdges(ctx, edge.OwnerUserID, slices.Sorted(maps.Keys(hosts)), now.Add(-cpnode.OnlineNodeWindow))
	if err != nil {
		return nil, err
	}
	for _, peer := range edges {
		if peer.NodeID != edge.NodeID && peer.HasEdgeMeshCompute {
			hosts[peer.HostFingerprint] = append(hosts[peer.HostFingerprint], peer.NodeID)
		}
	}
	return hosts, nil
}

func buildComputeEdgeProbes(ctx context.Context, edge cpnode.EdgeRoutingContext, now time.Time) ([]protocol.ComputeConnectivityProbe, error) {
	endpoints, err := cpnode.ListOnlineComputeNodesForProbes(ctx, edge.OwnerUserID, edge.ID, edge.HostFingerprint, now.Add(-cpnode.OnlineNodeWindow))
	if err != nil {
		return nil, err
	}
	probes := make([]protocol.ComputeConnectivityProbe, 0, len(endpoints))
	for _, endpoint := range endpoints {
		paths := computeUnixPath(edge, endpoint, 0, now)
		if len(paths) == 0 {
			continue
		}
		probes = append(probes, protocol.ComputeConnectivityProbe{
			NodeID: endpoint.ID,
			Paths:  paths,
		})
	}
	sort.Slice(probes, func(i, j int) bool { return probes[i].NodeID < probes[j].NodeID })
	return probes, nil
}

// BuildComputeConnectivityProbe signs instance-level probe paths from an Edge node to a Compute executor.
func BuildComputeConnectivityProbe(
	_ context.Context,
	edge cpnode.EdgeRoutingContext,
	executor cpnode.ProbeEndpoint,
) (*protocol.ComputeConnectivityProbe, error) {
	if edge.ID == 0 || executor.ID == 0 || edge.OwnerUserID != executor.OwnerUserID {
		return &protocol.ComputeConnectivityProbe{}, nil
	}
	paths := computeUnixPath(edge, executor, 0, time.Now().UTC())
	return &protocol.ComputeConnectivityProbe{
		NodeID: executor.ID,
		Paths:  paths,
	}, nil
}

func computeUnixPath(
	edge cpnode.EdgeRoutingContext,
	target cpnode.ProbeEndpoint,
	deploymentID uint,
	now time.Time,
) []protocol.ComputePath {
	targetHost := strings.TrimSpace(target.HostFingerprint)
	invokeSocket := strings.TrimSpace(target.InvokeSocket)
	if target.ID == 0 || len(target.SigningKey) == 0 || invokeSocket == "" ||
		targetHost == "" || strings.TrimSpace(edge.HostFingerprint) != targetHost {
		return nil
	}
	path := protocol.ComputePath{
		Kind:       pathKindLocalUnix,
		Priority:   pathPriorityLocalUnix,
		NodeID:     target.ID,
		SocketPath: invokeSocket,
		ExpiresAt:  now.Add(protocol.ComputeGrantTTL).Unix(),
	}
	protocol.SignComputePath(&path, target.SigningKey, target.ID, deploymentID, edge.ID)
	return []protocol.ComputePath{path}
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
