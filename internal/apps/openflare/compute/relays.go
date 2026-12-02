// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package compute

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tunnel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
)

const (
	onlineNodeWindow              = 60 * time.Second
	maxComputeRelayPaths          = 3
	defaultComputeRelayTTLSeconds = 180
	computeRelayTokenBytes        = 24
)

var (
	// ErrInvalidRelayRequest indicates invalid Compute relay attachment negotiation input.
	ErrInvalidRelayRequest = errors.New("invalidComputeRelayRequest")
	errInvalidNode         = errors.New("invalidComputeExecutorNode")
)

// EvaluateComputeOnboarding advertises Relays from the Compute node’s selected pool.
func EvaluateComputeOnboarding(ctx context.Context, executor *model.OpenFlareNode, now time.Time) (*protocol.ComputeOnboardingDirective, error) {
	directive, _, _, err := evaluateComputeOnboardingState(ctx, executor, now)
	return directive, err
}

func evaluateComputeOnboardingState(
	ctx context.Context,
	executor *model.OpenFlareNode,
	now time.Time,
) (*protocol.ComputeOnboardingDirective, map[uint]protocol.TunnelRelayCandidate, []model.ComputeRelayAttachment, error) {
	if executor == nil || executor.ID == 0 {
		return nil, nil, nil, errInvalidNode
	}
	var candidates []protocol.TunnelRelayCandidate
	var err error
	if executor.OwnerUserID != 0 && executor.HasCapability(protocol.ComputeEdgeIngressCapability) {
		candidates, err = tunnel.ComputeEdgeCandidates(ctx, executor.OwnerUserID, now)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	edgeIngress := len(candidates) != 0
	relayRequired := edgeIngress || (executor.ComputeConnectionMode == model.ComputePathKindRelay && executor.ComputeRelayPoolID > 0)
	relayReason := "relay_pool_not_selected"
	if edgeIngress {
		relayReason = "edge_ingress"
	} else if relayRequired {
		relayReason = "relay_selected"
	}
	directive := &protocol.ComputeOnboardingDirective{
		NodeID:        executor.ID,
		RelayRequired: relayRequired,
		RelayReason:   relayReason,
		MaxRelayPaths: maxComputeRelayPaths,
	}

	if !relayRequired {
		clearedRelays, err := repository.ClearComputeRelayAttachments(ctx, executor.ID)
		if err != nil {
			return nil, nil, nil, err
		}
		if len(clearedRelays) > 0 {
			notifyComputeRelayTopologyChanged(ctx, clearedRelays, nil)
		}
		return directive, nil, nil, nil
	}

	if !edgeIngress {
		candidates, err = listEligibleComputeRelays(ctx, executor.ComputeRelayPoolID, now)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	directive.CandidateRelays = candidates
	relaysByID := make(map[uint]protocol.TunnelRelayCandidate, len(candidates))
	for _, candidate := range candidates {
		relaysByID[candidate.ID] = candidate
	}

	attachments, err := repository.ListComputeRelayAttachmentsForNode(ctx, executor.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, att := range attachments {
		if att.LeaseExpiresAt.Before(now) {
			continue
		}
		relay, ok := relaysByID[att.RelayID]
		if !ok {
			continue
		}
		directive.Attachments = append(directive.Attachments, grantFromAttachment(att, relay))
	}
	return directive, relaysByID, attachments, nil
}

// NegotiateComputeRelays grants or updates Noise attachment leases directly between Compute and Relays.
func NegotiateComputeRelays(
	ctx context.Context,
	executor *model.OpenFlareNode,
	req protocol.ComputeRelayNegotiateRequest,
) (*protocol.ComputeRelayNegotiateResponse, error) {
	ctx = db.WithPrimaryReads(ctx)
	if executor == nil || executor.ID == 0 {
		return nil, errInvalidNode
	}
	now := time.Now().UTC()
	directive, relaysByID, existing, err := evaluateComputeOnboardingState(ctx, executor, now)
	if err != nil {
		return nil, err
	}
	leaseTTLSeconds := resolveComputeRelayLeaseSeconds(ctx)
	if !directive.RelayRequired || len(req.Desired) == 0 {
		clearedRelays, err := repository.ClearComputeRelayAttachments(ctx, executor.ID)
		if err != nil {
			return nil, err
		}
		if len(clearedRelays) > 0 {
			notifyComputeRelayTopologyChanged(ctx, clearedRelays, relaysByID)
		}
		return &protocol.ComputeRelayNegotiateResponse{
			LeaseTTLSeconds: int64(leaseTTLSeconds),
			Attachments:     []protocol.ComputeRelayAttachmentGrant{},
		}, nil
	}
	if len(req.Desired) > maxComputeRelayPaths {
		return nil, ErrInvalidRelayRequest
	}

	rows, grants, affectedRelays, err := buildNegotiatedRelayAttachments(executor.ID, req.Desired, existing, relaysByID, now, leaseTTLSeconds)
	if err != nil {
		return nil, err
	}
	if err := repository.ReplaceComputeRelayAttachments(ctx, executor.ID, rows); err != nil {
		return nil, err
	}
	notifyComputeRelayTopologyChanged(ctx, affectedRelays, relaysByID)
	return &protocol.ComputeRelayNegotiateResponse{
		LeaseTTLSeconds: int64(leaseTTLSeconds),
		Attachments:     grants,
	}, nil
}

func buildNegotiatedRelayAttachments(
	executorID uint,
	desired []protocol.TunnelDesiredAttachment,
	existing []model.ComputeRelayAttachment,
	relaysByID map[uint]protocol.TunnelRelayCandidate,
	now time.Time,
	leaseTTLSeconds int,
) ([]model.ComputeRelayAttachment, []protocol.ComputeRelayAttachmentGrant, []uint, error) {
	existingByRelay := make(map[uint]model.ComputeRelayAttachment, len(existing))
	affectedRelays := make([]uint, 0, len(desired)+len(existing))
	for _, row := range existing {
		existingByRelay[row.RelayID] = row
		affectedRelays = append(affectedRelays, row.RelayID)
	}

	expiresAt := now.Add(time.Duration(leaseTTLSeconds) * time.Second)
	seenRelay := make(map[uint]struct{}, len(desired))
	rows := make([]model.ComputeRelayAttachment, 0, len(desired))
	grants := make([]protocol.ComputeRelayAttachmentGrant, 0, len(desired))

	for _, want := range desired {
		if want.RelayID == 0 {
			return nil, nil, nil, ErrInvalidRelayRequest
		}
		if _, dup := seenRelay[want.RelayID]; dup {
			continue
		}
		seenRelay[want.RelayID] = struct{}{}
		transport := strings.ToLower(strings.TrimSpace(want.Transport))
		if transport != "" && transport != model.TunnelTransportNoise {
			return nil, nil, nil, ErrInvalidRelayRequest
		}
		relay, ok := relaysByID[want.RelayID]
		if !ok {
			return nil, nil, nil, ErrInvalidRelayRequest
		}
		sessionToken, err := reuseOrGenerateRelayToken(existingByRelay[relay.ID], now)
		if err != nil {
			return nil, nil, nil, err
		}
		row := model.ComputeRelayAttachment{
			ComputeNodeID:  executorID,
			RelayID:        relay.ID,
			ServiceName:    computeIngressServiceName(executorID, relay.ID, sessionToken),
			Transport:      model.TunnelTransportNoise,
			SessionToken:   sessionToken,
			RTTMs:          int64(max(0, want.RTTMs)),
			LeaseExpiresAt: expiresAt,
		}
		if prev := existingByRelay[relay.ID]; prev.SessionToken == sessionToken {
			row.RelayVerified = prev.RelayVerified
		}
		rows = append(rows, row)
		grants = append(grants, grantFromAttachment(row, relay))
		affectedRelays = append(affectedRelays, relay.ID)
	}
	return rows, grants, affectedRelays, nil
}

func reuseOrGenerateRelayToken(prev model.ComputeRelayAttachment, now time.Time) (string, error) {
	if prev.SessionToken != "" && prev.LeaseExpiresAt.After(now) {
		return prev.SessionToken, nil
	}
	return generateRandomComputeRelayToken()
}

// RelayServiceName returns the canonical Rathole service identifier for a Compute node.
func RelayServiceName(computeNodeID uint) string {
	return fmt.Sprintf("%s%d", model.ComputeRelayServicePrefix, computeNodeID)
}

func computeIngressServiceName(nodeID, targetID uint, token string) string {
	if targetID < protocol.EdgeAttachmentTargetBase {
		return RelayServiceName(nodeID)
	}
	// A stale proof for a prior attachment must not verify the replacement.
	digest := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%s_%x", RelayServiceName(nodeID), digest[:12])
}

// PersistEdgeComputeObservations validates and upserts probe/call path observations reported by an Edge node.
func PersistEdgeComputeObservations(
	ctx context.Context,
	edge *model.OpenFlareNode,
	reports []protocol.ComputePathObservationReport,
	observedFallback time.Time,
) error {
	if edge == nil || len(reports) == 0 {
		return nil
	}
	if observedFallback.IsZero() {
		observedFallback = time.Now().UTC()
	}
	rows := make([]model.ComputePathObservation, 0, len(reports))
	for _, rep := range reports {
		if rep.ComputeNodeID == 0 || rep.ComputeNodeID == edge.ID {
			continue
		}
		kind := strings.TrimSpace(rep.PathKind)
		switch kind {
		case model.ComputePathKindLocalUnix, model.ComputePathKindDirect, model.ComputePathKindRelay:
		default:
			continue
		}
		relayID := rep.RelayID
		if kind != model.ComputePathKindRelay {
			relayID = 0
		}
		source := strings.TrimSpace(rep.Source)
		if source != "call" {
			source = "probe"
		}
		outcome := strings.TrimSpace(rep.Outcome)
		if outcome == "" {
			outcome = model.ComputeOutcomeUnreachable
		}
		diag := strings.TrimSpace(rep.DiagnosticCode)
		if diag == "" {
			diag = model.ClassifyComputeDiagnosticCode(outcome, int(rep.HTTPCode))
		}
		obsTime := observedFallback
		if rep.ObservedAtUnix > 0 {
			obsTime = time.Unix(rep.ObservedAtUnix, 0).UTC()
		}
		rows = append(rows, model.ComputePathObservation{
			EdgeNodeID:     edge.ID,
			ComputeNodeID:  rep.ComputeNodeID,
			PathKind:       kind,
			RelayID:        relayID,
			Source:         source,
			Outcome:        outcome,
			DiagnosticCode: diag,
			RTTMs:          rep.RTTMs,
			HTTPCode:       int(rep.HTTPCode),
			Detail:         strings.TrimSpace(rep.Detail),
			ObservedAt:     obsTime,
		})
	}
	return repository.UpsertComputePathObservations(ctx, rows)
}

func listEligibleComputeRelays(ctx context.Context, poolID uint, now time.Time) ([]protocol.TunnelRelayCandidate, error) {
	relays, err := repository.ListAvailableRelaysByPool(ctx, poolID, now.Add(-onlineNodeWindow))
	if err != nil {
		return nil, err
	}
	candidates := make([]protocol.TunnelRelayCandidate, 0, len(relays))
	for i := range relays {
		r := relays[i]
		if !r.HasCapability(protocol.ComputeIngressCapability) {
			continue
		}
		gateway := protocol.RelayGatewayEndpoint(r.GatewayAddr, r.PublicAddr, r.GatewayPort, r.GatewayTLS)
		if gateway == nil {
			continue
		}
		var supported []string
		_ = json.Unmarshal([]byte(r.SupportedTransportsJSON), &supported)
		if len(supported) > 0 && !slices.ContainsFunc(supported, func(t string) bool {
			return strings.EqualFold(strings.TrimSpace(t), model.TunnelTransportNoise)
		}) {
			continue
		}
		candidates = append(candidates, protocol.TunnelRelayCandidate{
			ID:                  r.ID,
			RelayID:             r.RelayID,
			PoolID:              r.PoolID,
			Name:                r.Name,
			PublicAddr:          r.PublicAddr,
			TransportPort:       r.TransportPort,
			WSPort:              r.WSPort,
			GatewayAddr:         gateway.Hostname(),
			GatewayPort:         r.GatewayPort,
			GatewayTLS:          r.GatewayTLS,
			HealthPath:          protocol.RelayHealthPath,
			SupportedTransports: []string{model.TunnelTransportNoise},
			NoisePublicKey:      r.NoisePublicKey,
			GeoName:             r.GeoName,
			GeoLatitude:         cloneRelayCoord(r.GeoLatitude),
			GeoLongitude:        cloneRelayCoord(r.GeoLongitude),
			ZoneTag:             r.ZoneTag,
			Weight:              r.Weight,
			Draining:            r.Draining,
		})
	}
	return candidates, nil
}

func grantFromAttachment(att model.ComputeRelayAttachment, relay protocol.TunnelRelayCandidate) protocol.ComputeRelayAttachmentGrant {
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

func resolveComputeRelayLeaseSeconds(ctx context.Context) int {
	val, err := repository.GetIntByKey(ctx, model.ConfigKeyTunnelLeaseTTLSeconds)
	if err == nil && val > 0 {
		return val
	}
	return defaultComputeRelayTTLSeconds
}

func generateRandomComputeRelayToken() (string, error) {
	buf := make([]byte, computeRelayTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "cmp_" + base64.RawURLEncoding.EncodeToString(buf), nil
}

func notifyComputeRelayTopologyChanged(ctx context.Context, relayIDs []uint, relaysByID map[uint]protocol.TunnelRelayCandidate) {
	seen := make(map[uint]struct{}, len(relayIDs))
	for _, relayID := range relayIDs {
		if relayID == 0 {
			continue
		}
		if _, dup := seen[relayID]; dup {
			continue
		}
		seen[relayID] = struct{}{}
		if relayID >= protocol.EdgeAttachmentTargetBase {
			continue // Edge receives the change through the Agent config notification below.
		}
		if relay, ok := relaysByID[relayID]; ok {
			websocket.NotifyTunnelRelayChanged(ctx, relay.RelayID)
			continue
		}
		if relay, err := repository.GetTunnelRelayByID(ctx, relayID); err == nil && relay != nil {
			websocket.NotifyTunnelRelayChanged(ctx, relay.RelayID)
		}
	}
	websocket.NotifyAgentConfigChanged(ctx)
}

func cloneRelayCoord(src *float64) *float64 {
	if src == nil {
		return nil
	}
	v := *src
	return &v
}
