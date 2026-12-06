// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	cf "github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
	cptunnel "github.com/Rain-kl/OpenFlare/internal/controlplane/tunnel"

	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

// RegisterWithAccessToken registers an agent on a reserved node token.
func RegisterWithAccessToken(ctx context.Context, authNode *cpnode.OpenFlareNode, payload protocol.NodePayload) (*protocol.RegisterNodeResponse, error) {
	_ = ofgeoip.EnsureRuntimeProvider(ctx)
	payload.ComputeCapacity = nil
	payload = normalizeNodePayload(payload)
	if authNode == nil {
		return nil, newAgentError(http.StatusNotFound, errNodeNotFound)
	}
	if err := validateNodePayload(payload); err != nil {
		return nil, err
	}
	record, err := cpnode.GetNodeByAccessToken(ctx, authNode.AccessToken)
	if err != nil {
		return nil, err
	}
	if record.IsQuarantined() {
		return nil, newAgentError(http.StatusForbidden, errNodeQuarantined)
	}
	if payload.Engine == enginePingora && record.NodeType != nodeTypeEdge {
		return nil, newAgentConflictError(errNodeEngineChanged)
	}
	previous := *record
	migrating := previous.LastSeenAt != nil && previous.Engine != payload.Engine
	if migrating {
		if previous.Engine != engineOpenResty || payload.Engine != enginePingora {
			return nil, newAgentConflictError(errNodeEngineChanged)
		}
		release, releaseErr := publication.ActiveSiteRelease(ctx, "pingora")
		if releaseErr != nil && !isActiveConfigNotFound(releaseErr) {
			return nil, releaseErr
		}
		if release == nil || release.PayloadChecksum == "" {
			return nil, newAgentConflictError(errPingoraReleaseRequired)
		}
	}
	applyNodeRuntime(ctx, record, payload, true)
	if err = persistNodeRuntime(ctx, &previous, record); err != nil {
		return nil, err
	}
	return &protocol.RegisterNodeResponse{
		NodeID:      record.NodeID,
		AccessToken: record.AccessToken,
		Name:        record.Name,
	}, nil
}

func runtimeState(record *cpnode.OpenFlareNode) cpnode.RuntimeState {
	return cpnode.RuntimeState{
		Status:                    record.Status,
		OpenrestyStatus:           record.OpenrestyStatus,
		Name:                      record.Name,
		IP:                        record.IP,
		ASN:                       record.ASN,
		ASNOrg:                    record.ASNOrg,
		GeoName:                   record.GeoName,
		GeoSource:                 record.GeoSource,
		Version:                   record.Version,
		ExtVersion:                record.ExtVersion,
		Engine:                    record.Engine,
		ContractVersion:           record.ContractVersion,
		CapabilitiesJSON:          record.CapabilitiesJSON,
		HostFingerprint:           record.HostFingerprint,
		ComputeInvokeSocket:       record.ComputeInvokeSocket,
		OFCPeerPort:               record.OFCPeerPort,
		TunnelIngressLivePort:     record.TunnelIngressLivePort,
		OFCPeerCertificate:        record.OFCPeerCertificate,
		OFCPeerLinksJSON:          record.OFCPeerLinksJSON,
		OFCPeerLinksAt:            record.OFCPeerLinksAt,
		OpenrestyMessage:          record.OpenrestyMessage,
		OpenrestyConnections:      record.OpenrestyConnections,
		CurrentVersion:            record.CurrentVersion,
		LastError:                 record.LastError,
		UpdateRequested:           record.UpdateRequested,
		UpdateChannel:             record.UpdateChannel,
		UpdateTag:                 record.UpdateTag,
		RestartOpenrestyRequested: record.RestartOpenrestyRequested,
		GeoLatitude:               record.GeoLatitude,
		GeoLongitude:              record.GeoLongitude,
		LastSeenAt:                record.LastSeenAt,
		ComputeCapacityJSON:       record.ComputeCapacityJSON,
		ComputeCapacityAt:         record.ComputeCapacityAt,
	}
}

func persistNodeRuntime(ctx context.Context, previous, current *cpnode.OpenFlareNode) error {
	replaced, err := cpnode.SaveRuntime(ctx, current.ID, current.AccessToken, runtimeState(previous), runtimeState(current))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return newAgentConflictError(errNodeEngineChanged)
	}
	if err != nil {
		return err
	}
	RefreshAccessTokenCache(ctx, current)
	reportedAt := *current.LastSeenAt
	listener.EmitNodeConnectionChanged(ctx, cpnode.StatusRef(current), replaced.Status, current.Status, reportedAt)
	if replaced.LastSeenAt != nil && !replaced.LastSeenAt.IsZero() &&
		(current.NodeType == "" || current.NodeType == cpnode.OpenFlareEdgeNodeType) {
		listener.EmitNodeHealthChanged(ctx, cpnode.StatusRef(current), normalizeOpenrestyStatus(replaced.OpenrestyStatus), current.OpenrestyStatus, reportedAt)
	}
	return nil
}

// RegisterWithDiscovery registers a new node using the global discovery token.
func RegisterWithDiscovery(ctx context.Context, payload protocol.NodePayload, registrationKey string) (*protocol.RegisterNodeResponse, error) {
	_ = ofgeoip.EnsureRuntimeProvider(ctx)
	payload.ComputeCapacity = nil
	payload = normalizeNodePayload(payload)
	if err := validateNodePayload(payload); err != nil {
		return nil, err
	}

	nodeID, accessToken, err := newDiscoveryIdentity(registrationKey)
	if err != nil {
		return nil, err
	}
	ownerID, err := identity.SingleActiveAdminID(ctx)
	if err != nil {
		return nil, err
	}

	nodeName := payload.Name
	if nodeName == "" {
		nodeName = nodeID
	}

	record := &cpnode.OpenFlareNode{
		OwnerUserID:      ownerID,
		NodeID:           nodeID,
		Name:             nodeName,
		AccessToken:      accessToken,
		Status:           nodeStatusOnline,
		NodeType:         nodeTypeEdge,
		CapabilitiesJSON: "[]",
		UpdateChannel:    releaseChannelStable,
		Engine:           normalizeEngine(payload.Engine),
		ContractVersion:  payload.ContractVersion,
	}
	applyNodeRuntime(ctx, record, payload, false)

	input := cpnode.DiscoveredEdge{
		OwnerUserID: ownerID, NodeID: nodeID, AccessToken: accessToken,
		Runtime: runtimeState(record), Retryable: registrationKey != "",
	}
	var created bool
	err = cptunnel.WithTunnelPortLock(func() error {
		var registerErr error
		created, registerErr = cpnode.RegisterDiscoveredEdge(ctx, input, cptunnel.IngressAvailable)
		return registerErr
	})
	if err != nil {
		if isUniqueConstraintError(err) {
			return nil, newAgentConflictError(errNodeIDConflict)
		}
		return nil, err
	}
	record, err = cpnode.GetNodeByNodeID(db.WithPrimaryReads(ctx), nodeID)
	if err != nil {
		return nil, err
	}
	if record.NodeType != nodeTypeEdge || subtle.ConstantTimeCompare([]byte(record.AccessToken), []byte(accessToken)) != 1 {
		return nil, newAgentConflictError(errRegistrationCredentialChanged)
	}
	RefreshAccessTokenCache(ctx, record)
	listener.EmitNodeRegistered(ctx, record.NodeID)
	if created {
		listener.EmitNodeConnectionChanged(ctx, cpnode.StatusRef(record), "pending", record.Status, *record.LastSeenAt)
	}
	return &protocol.RegisterNodeResponse{
		NodeID:      record.NodeID,
		AccessToken: record.AccessToken,
		Name:        record.Name,
	}, nil
}

func newDiscoveryIdentity(registrationKey string) (string, string, error) {
	if registrationKey != "" {
		id, token, err := cpnode.DeriveDiscoveryCredentials(registrationKey)
		if errors.Is(err, cpnode.ErrInvalidRegistrationKey) {
			return "", "", newAgentError(http.StatusUnauthorized, errRegistrationKeyInvalid)
		}
		return id, token, err
	}
	nodeID, err := cpnode.NewServerNodeID()
	if err != nil {
		return "", "", err
	}
	token, err := cpnode.NewAccessToken()
	return nodeID, token, err
}

// HeartbeatNode updates runtime state and returns agent settings.
func HeartbeatNode(ctx context.Context, authNode *cpnode.OpenFlareNode, payload protocol.NodePayload) (*HeartbeatResponse, error) {
	_ = ofgeoip.EnsureRuntimeProvider(ctx)
	if authNode == nil {
		return nil, newAgentError(http.StatusNotFound, errNodeNotFound)
	}
	payload.NodeID = authNode.NodeID
	payload = normalizeNodePayload(payload)
	if err := validateNodePayload(payload); err != nil {
		return nil, err
	}

	// Heartbeats renew the token cache. Load current settings from the database
	// so admin changes are visible across controller instances.
	authNode, err := LoadHeartbeatNode(ctx, authNode)
	if err != nil {
		return nil, err
	}
	if authNode.IsQuarantined() {
		return nil, newAgentError(http.StatusForbidden, errNodeQuarantined)
	}
	if payload.Engine != normalizeEngine(authNode.Engine) {
		return nil, newAgentConflictError(errNodeEngineChanged)
	}
	previous := *authNode
	restartEdgeNow := authNode.RestartOpenrestyRequested
	applyNodeRuntime(ctx, authNode, payload, true)
	authNode.RestartOpenrestyRequested = false

	if err := persistNodeRuntime(ctx, &previous, authNode); err != nil {
		return nil, err
	}
	if previous.IP != authNode.IP && isPublicNodeIP(authNode.IP) {
		if _, dispatchErr := cf.DispatchNodeSync(ctx, authNode.ID, "cloudflare_agent_ip_update"); dispatchErr != nil {
			logger.ErrorF(ctx, "[Cloudflare] enqueue heartbeat node sync failed: node_id=%d error=%v", authNode.ID, dispatchErr)
		}
	}

	reportedAt := time.Now().UTC()
	if authNode.LastSeenAt != nil {
		reportedAt = authNode.LastSeenAt.UTC()
	}
	PersistHeartbeatObservability(ctx, authNode.NodeID, payload, reportedAt)
	if changed, proofErr := tunnel.VerifyEdgeTunnelReport(ctx, authNode, payload.TunnelIngress, reportedAt); proofErr != nil {
		logger.ErrorF(ctx, "verify Tunnel ingress attachments for edge %s: %v", authNode.NodeID, proofErr)
	} else if changed {
		websocket.NotifyAgentConfigChanged(ctx)
	}
	recordComputeMetrics(ctx, authNode, payload.ComputeMetrics, reportedAt)
	if len(payload.ComputePathObservations) > 0 {
		obsNode := cpobs.EdgeObservationNode{ID: authNode.ID, OwnerUserID: authNode.OwnerUserID}
		if obsErr := cpobs.PersistEdgeComputeObservations(ctx, obsNode, payload.ComputePathObservations, reportedAt); obsErr != nil {
			logger.ErrorF(ctx, "persist compute path observations for edge %s: %v", authNode.NodeID, obsErr)
		}
	}

	settings := buildAgentSettings(ctx, restartEdgeNow)
	if err := reconcileHeartbeatEdgeUpdate(ctx, authNode, payload, settings); err != nil {
		return nil, err
	}
	ctx = withOFCPolicy(ctx, authNode)
	refreshOFCTopology(ctx, authNode)
	if authNode.HasCapability(protocol.ComputeExecutorCapability) {
		if err := cpcompute.ReconcileNodeTargets(ctx, computeExecutorFromNode(authNode)); err != nil {
			return nil, err
		}
	}
	result := &HeartbeatResponse{
		Config:        configManifest(ctx, authNode, payload.LatestConfigVersion),
		Node:          authNode,
		AgentSettings: settings,
	}
	if payload.ComputeRoutingSupported {
		populateEdgeComputeRouting(ctx, authNode, result, payload.ComputeRollingSupported)
	}
	return result, nil
}

func edgeRoutingContextFromNode(n *cpnode.OpenFlareNode) cpnode.EdgeRoutingContext {
	if n == nil {
		return cpnode.EdgeRoutingContext{}
	}
	return cpnode.EdgeRoutingContext{
		ID:                    n.ID,
		NodeID:                n.NodeID,
		OwnerUserID:           n.OwnerUserID,
		HostFingerprint:       n.HostFingerprint,
		OFCPeerPort:           n.OFCPeerPort,
		HasComputeEdgeIngress: n.HasCapability(protocol.ComputeEdgeIngressCapability),
		HasEdgeMeshCompute:    n.HasCapability(protocol.EdgeMeshComputeCapability),
	}
}

func populateEdgeComputeRouting(ctx context.Context, authNode *cpnode.OpenFlareNode, result *HeartbeatResponse, rolling bool) {
	build := publication.BuildComputeRouting
	if rolling {
		build = publication.BuildRollingComputeRouting
	}
	releases, routes, probes, err := build(ctx, edgeRoutingContextFromNode(authNode))
	if err != nil {
		logger.ErrorF(ctx, "describe Compute routing for edge %s: %v", authNode.NodeID, err)
		return
	}
	result.ComputeReleases = &releases
	result.ComputeRoutes = &routes
	if probes != nil {
		result.ComputeProbes = &probes
	}
}

func reconcileHeartbeatEdgeUpdate(ctx context.Context, authNode *cpnode.OpenFlareNode, payload protocol.NodePayload, settings *protocol.AgentSettings) error {
	updateTag := authNode.UpdateTag
	hasPendingUpdate := authNode.UpdateRequested && strings.HasPrefix(updateTag, "edge-v")
	if payload.EdgeUpdateSupported && payload.EdgeUpdateReady && hasPendingUpdate &&
		updateTag == "edge-v"+strings.TrimPrefix(payload.Version, "edge-v") {
		if err := cpnode.AcknowledgeEdgeUpdate(ctx, authNode); err != nil {
			return err
		}
		authNode.UpdateRequested = false
		authNode.UpdateChannel = releaseChannelStable
		authNode.UpdateTag = ""
		hasPendingUpdate = false
	}
	if payload.EdgeUpdateSupported && (authNode.AutoUpdateEnabled || hasPendingUpdate) {
		settings.EdgeUpdate = &protocol.EdgeUpdateSettings{
			Repo:       node.AgentUpdateRepo(ctx),
			AutoUpdate: authNode.AutoUpdateEnabled,
		}
		if hasPendingUpdate {
			settings.EdgeUpdate.Tag = updateTag
		}
	}
	return nil
}

// ReportApplyLog records an agent apply result.
func ReportApplyLog(ctx context.Context, payload protocol.ApplyLogPayload) (*publication.ApplyLog, error) {
	now := time.Now().UTC()
	payload = normalizeApplyLogPayload(payload)
	if payload.NodeID == "" {
		return nil, newAgentValidationError(errNodeIDRequired)
	}
	if payload.Version == "" {
		return nil, newAgentValidationError(errVersionRequired)
	}
	if payload.Result != applyResultOK && payload.Result != applyResultWarn && payload.Result != applyResultFailed {
		return nil, newAgentValidationError(errInvalidApplyResult)
	}

	return publication.RecordApplyLog(ctx, payload, now)
}

// ValidateDiscoveryToken delegates to the node package discovery token helper
// and translates client-correctable failures into agent error semantics.
func ValidateDiscoveryToken(ctx context.Context, token string) error {
	err := node.ValidateDiscoveryToken(ctx, token)
	if err == nil {
		return nil
	}
	if node.IsValidationError(err) {
		return newAgentValidationError(err.Error())
	}
	return err
}
