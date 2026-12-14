// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package compute

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/compute/internal/store"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const (
	maxComputeRelayPaths          = 3
	defaultComputeRelayTTLSeconds = 180
	computeRelayTokenBytes        = 24
	relayServiceDigestBytes       = 12
	nodesPerSessionPair           = 2
)

// EvaluateOnboarding advertises same-owner Edge ingress listeners to a Compute executor.
func EvaluateOnboarding(ctx context.Context, exec ExecutorContext, now time.Time) (*protocol.ComputeOnboardingDirective, error) {
	directive, _, _, err := evaluateOnboardingState(ctx, exec, now)
	return directive, err
}

func evaluateOnboardingState(
	ctx context.Context,
	exec ExecutorContext,
	now time.Time,
) (*protocol.ComputeOnboardingDirective, map[uint]protocol.TunnelRelayCandidate, []store.EdgeAttachmentRow, error) {
	if exec.ID == 0 {
		return nil, nil, nil, ErrInvalidNode
	}
	var candidates []protocol.TunnelRelayCandidate
	var err error
	if exec.OwnerUserID != 0 && exec.HasComputeEdgeIngress {
		candidates, err = cpnode.ListComputeEdgeIngressCandidates(ctx, exec.OwnerUserID, now)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	relayRequired := len(candidates) != 0
	directive := &protocol.ComputeOnboardingDirective{
		NodeID:        exec.ID,
		RelayRequired: relayRequired,
		RelayReason:   "edge_ingress",
		MaxRelayPaths: maxComputeRelayPaths,
	}

	if !relayRequired {
		clearedRelays, err := store.ClearEdgeAttachments(ctx, exec.ID)
		if err != nil {
			return nil, nil, nil, err
		}
		if len(clearedRelays) > 0 {
			listener.EmitAgentConfigChanged(ctx, listener.AgentConfigChanged{})
		}
		return directive, nil, nil, nil
	}

	directive.CandidateRelays = candidates
	relaysByID := make(map[uint]protocol.TunnelRelayCandidate, len(candidates))
	for _, candidate := range candidates {
		relaysByID[candidate.ID] = candidate
	}

	attachments, err := store.ListEdgeAttachmentsForNode(ctx, exec.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, att := range attachments {
		if att.LeaseExpiresAt.Before(now) {
			continue
		}
		relay, ok := relaysByID[protocol.EdgeAttachmentTargetBase+att.EdgeNodeID]
		if !ok {
			continue
		}
		directive.Attachments = append(directive.Attachments, grantFromAttachment(att, relay))
	}
	return directive, relaysByID, attachments, nil
}

// NegotiateRelays grants or renews Noise attachment leases between a Compute executor and owner Edge listeners.
func NegotiateRelays(
	ctx context.Context,
	exec ExecutorContext,
	req protocol.ComputeRelayNegotiateRequest,
	leaseTTLSeconds int,
) (*protocol.ComputeRelayNegotiateResponse, error) {
	ctx = db.WithPrimaryReads(ctx)
	if exec.ID == 0 {
		return nil, ErrInvalidNode
	}
	now := time.Now().UTC()
	directive, relaysByID, existing, err := evaluateOnboardingState(ctx, exec, now)
	if err != nil {
		return nil, err
	}
	if leaseTTLSeconds <= 0 {
		leaseTTLSeconds = defaultComputeRelayTTLSeconds
	}
	if !directive.RelayRequired || len(req.Desired) == 0 {
		clearedRelays, err := store.ClearEdgeAttachments(ctx, exec.ID)
		if err != nil {
			return nil, err
		}
		if len(clearedRelays) > 0 {
			listener.EmitAgentConfigChanged(ctx, listener.AgentConfigChanged{})
		}
		return &protocol.ComputeRelayNegotiateResponse{
			LeaseTTLSeconds: int64(leaseTTLSeconds),
			Attachments:     []protocol.ComputeRelayAttachmentGrant{},
		}, nil
	}
	if len(req.Desired) > maxComputeRelayPaths {
		return nil, ErrInvalidRelayRequest
	}

	rows, grants, err := buildNegotiatedRelayAttachments(exec.ID, req.Desired, existing, relaysByID, now, leaseTTLSeconds)
	if err != nil {
		return nil, err
	}
	if err := store.ReplaceEdgeAttachments(ctx, exec.ID, rows); err != nil {
		return nil, err
	}
	listener.EmitAgentConfigChanged(ctx, listener.AgentConfigChanged{})
	return &protocol.ComputeRelayNegotiateResponse{
		LeaseTTLSeconds: int64(leaseTTLSeconds),
		Attachments:     grants,
	}, nil
}

func buildNegotiatedRelayAttachments(
	executorID uint,
	desired []protocol.TunnelDesiredAttachment,
	existing []store.EdgeAttachmentRow,
	relaysByID map[uint]protocol.TunnelRelayCandidate,
	now time.Time,
	leaseTTLSeconds int,
) ([]store.EdgeAttachmentRow, []protocol.ComputeRelayAttachmentGrant, error) {
	existingByRelay := make(map[uint]store.EdgeAttachmentRow, len(existing))
	for _, row := range existing {
		existingByRelay[protocol.EdgeAttachmentTargetBase+row.EdgeNodeID] = row
	}

	expiresAt := now.Add(time.Duration(leaseTTLSeconds) * time.Second)
	seenRelay := make(map[uint]struct{}, len(desired))
	rows := make([]store.EdgeAttachmentRow, 0, len(desired))
	grants := make([]protocol.ComputeRelayAttachmentGrant, 0, len(desired))

	for _, want := range desired {
		if want.RelayID == 0 {
			return nil, nil, ErrInvalidRelayRequest
		}
		if _, dup := seenRelay[want.RelayID]; dup {
			continue
		}
		seenRelay[want.RelayID] = struct{}{}
		transport := strings.ToLower(strings.TrimSpace(want.Transport))
		if transport != "" && transport != TunnelTransportNoise {
			return nil, nil, ErrInvalidRelayRequest
		}
		relay, ok := relaysByID[want.RelayID]
		if !ok {
			return nil, nil, ErrInvalidRelayRequest
		}
		sessionToken, err := reuseOrGenerateRelayToken(existingByRelay[relay.ID], now)
		if err != nil {
			return nil, nil, err
		}
		row := store.EdgeAttachmentRow{
			ComputeNodeID:  executorID,
			EdgeNodeID:     relay.ID - protocol.EdgeAttachmentTargetBase,
			ServiceName:    computeIngressServiceName(executorID, sessionToken),
			Transport:      TunnelTransportNoise,
			SessionToken:   sessionToken,
			RTTMs:          int64(max(0, want.RTTMs)),
			LeaseExpiresAt: expiresAt,
		}
		if prev := existingByRelay[relay.ID]; prev.SessionToken == sessionToken {
			row.RelayVerified = prev.RelayVerified
		}
		rows = append(rows, row)
		grants = append(grants, grantFromAttachment(row, relay))
	}
	return rows, grants, nil
}

// RecordComputeHeartbeatEdgeStates persists a Compute node's reported relay connectivity telemetry.
func RecordComputeHeartbeatEdgeStates(ctx context.Context, computeNodeID uint, items []protocol.ComputeConnectedRelayReport, now time.Time) error {
	rttByRelay := make(map[uint]int64, len(items))
	streamsByRelay := make(map[uint]int64, len(items))
	errorsByRelay := make(map[uint]string, len(items))
	for _, item := range items {
		if item.RelayID < protocol.EdgeAttachmentTargetBase {
			continue
		}
		edgeID := item.RelayID - protocol.EdgeAttachmentTargetBase
		lastErr := strings.TrimSpace(item.LastError)
		if lastErr != "" && strings.EqualFold(strings.TrimSpace(item.State), "failed") {
			errorsByRelay[edgeID] = lastErr
			continue
		}
		rttByRelay[edgeID] = max(0, item.RTTMs)
		streamsByRelay[edgeID] = max(0, item.ActiveStreams)
		if lastErr != "" {
			errorsByRelay[edgeID] = lastErr
		}
	}
	return store.UpdateComputeHeartbeatEdgeStates(ctx, computeNodeID, now, rttByRelay, streamsByRelay, errorsByRelay)
}

// RecordEdgeHeartbeatComputeStates records Edge-verified Compute Noise attachment proofs.
func RecordEdgeHeartbeatComputeStates(ctx context.Context, edgeID uint, now time.Time, verified map[string]struct{ RTTMs, ActiveStreams int64 }) (bool, error) {
	return store.UpdateEdgeHeartbeatComputeStates(ctx, edgeID, now, verified)
}

// ListEdgeAttachments lists active Compute-to-Edge sessions for ownerID, preserving pending sessions when edgeID is specified.
func ListEdgeAttachments(ctx context.Context, ownerID uint64, edgeID uint, now, freshSince time.Time) ([]EdgeSession, error) {
	if ownerID == 0 {
		return nil, nil
	}
	sessions, err := loadEdgeSessions(ctx, ownerID, edgeID, now, freshSince, edgeID == 0)
	// Only the attachment's own ingress needs its verification key. Route
	// discovery signs with the candidate keys already loaded by publication.
	if err != nil || edgeID == 0 || len(sessions) == 0 {
		return sessions, err
	}
	ids := make([]uint, len(sessions))
	for i := range sessions {
		ids[i] = sessions[i].ComputeNodeID
	}
	auth, err := cpnode.BatchDirectComputeAuth(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i, id := range ids {
		sessions[i].ComputeCallKey = auth[id].MeshPublicKey
	}
	return sessions, nil
}

// ListAllEdgeSessions lists all active Compute-to-Edge sessions across owners for topology views.
func ListAllEdgeSessions(ctx context.Context, now time.Time) ([]EdgeSession, error) {
	return loadEdgeSessions(ctx, 0, 0, now, time.Time{}, false)
}

func loadEdgeSessions(ctx context.Context, ownerID uint64, edgeID uint, now, freshSince time.Time, verifiedOnly bool) ([]EdgeSession, error) {
	rows, err := store.ListActiveEdgeAttachments(ctx, now, edgeID, freshSince, verifiedOnly)
	if err != nil || len(rows) == 0 {
		return nil, err
	}

	nodeSet := make(map[uint]struct{}, len(rows)*nodesPerSessionPair)
	for _, row := range rows {
		nodeSet[row.ComputeNodeID] = struct{}{}
		nodeSet[row.EdgeNodeID] = struct{}{}
	}
	nodeMeta, err := cpnode.ListBasicMetaByIDs(ctx, slices.Sorted(maps.Keys(nodeSet)))
	if err != nil {
		return nil, err
	}

	sessions := make([]EdgeSession, 0, len(rows))
	for _, row := range rows {
		compMeta, hasComp := nodeMeta[row.ComputeNodeID]
		edgeMeta, hasEdge := nodeMeta[row.EdgeNodeID]
		if !hasComp || !hasEdge || !eligibleEdgeSessionPair(compMeta, edgeMeta, ownerID, freshSince, verifiedOnly) {
			continue
		}
		sessions = append(sessions, EdgeSession{
			ID:               row.ID,
			ComputeNodeID:    row.ComputeNodeID,
			EdgeNodeID:       row.EdgeNodeID,
			ServiceName:      row.ServiceName,
			Transport:        row.Transport,
			SessionToken:     row.SessionToken,
			RTTMs:            row.RTTMs,
			ActiveStreams:    row.ActiveStreams,
			ComputeVerified:  row.ComputeVerified,
			RelayVerified:    row.RelayVerified,
			LastError:        row.LastError,
			LeaseExpiresAt:   row.LeaseExpiresAt,
			ObservedAt:       row.ObservedAt,
			CreatedAt:        row.CreatedAt,
			UpdatedAt:        row.UpdatedAt,
			EdgeNodePublicID: edgeMeta.NodeID,
		})
	}
	return sessions, nil
}

func eligibleEdgeSessionPair(comp, edge cpnode.BasicMeta, ownerID uint64, freshSince time.Time, verifiedOnly bool) bool {
	if comp.NodeType != cpnode.ComputeNodeType || comp.Quarantined {
		return false
	}
	if edge.NodeType != cpnode.EdgeNodeType || edge.Engine != cpnode.EnginePingora || edge.Quarantined || edge.OwnerUserID == 0 {
		return false
	}
	if edge.OwnerUserID != comp.OwnerUserID || edge.TunnelIngressPort == 0 {
		return false
	}
	if ownerID != 0 && edge.OwnerUserID != ownerID {
		return false
	}
	if verifiedOnly {
		if edge.LastSeenAt == nil || edge.LastSeenAt.Before(freshSince) || edge.TunnelIngressLivePort != edge.TunnelIngressPort {
			return false
		}
	}
	return true
}

func reuseOrGenerateRelayToken(prev store.EdgeAttachmentRow, now time.Time) (string, error) {
	if prev.SessionToken != "" && prev.LeaseExpiresAt.After(now) {
		return prev.SessionToken, nil
	}
	return generateRandomComputeRelayToken()
}

func computeIngressServiceName(nodeID uint, token string) string {
	// A stale proof for a prior attachment must not verify the replacement.
	digest := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%s%d_%x", ComputeRelayServicePrefix, nodeID, digest[:relayServiceDigestBytes])
}

func grantFromAttachment(att store.EdgeAttachmentRow, relay protocol.TunnelRelayCandidate) protocol.ComputeRelayAttachmentGrant {
	return protocol.ComputeRelayAttachmentGrant{
		RelayID:        relay.ID,
		RelayPublicID:  relay.RelayID,
		RelayName:      relay.Name,
		ServiceName:    att.ServiceName,
		Transport:      att.Transport,
		Token:          att.SessionToken,
		NoisePublicKey: relay.NoisePublicKey,
		PublicAddr:     relay.PublicAddr,
		TransportPort:  relay.TransportPort,
		ExpiresAtUnix:  att.LeaseExpiresAt.Unix(),
		Verified:       att.RelayVerified,
		RTTMs:          att.RTTMs,
	}
}

func generateRandomComputeRelayToken() (string, error) {
	buf := make([]byte, computeRelayTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "cmp_" + base64.RawURLEncoding.EncodeToString(buf), nil
}
