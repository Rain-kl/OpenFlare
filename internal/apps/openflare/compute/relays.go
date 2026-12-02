// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package compute

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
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

// EvaluateComputeOnboarding advertises same-owner Edge listeners to a Compute node.
func EvaluateComputeOnboarding(ctx context.Context, executor *model.OpenFlareNode, now time.Time) (*protocol.ComputeOnboardingDirective, error) {
	directive, _, _, err := evaluateComputeOnboardingState(ctx, executor, now)
	return directive, err
}

func evaluateComputeOnboardingState(
	ctx context.Context,
	executor *model.OpenFlareNode,
	now time.Time,
) (*protocol.ComputeOnboardingDirective, map[uint]protocol.TunnelRelayCandidate, []model.ComputeEdgeAttachment, error) {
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
	relayRequired := len(candidates) != 0
	directive := &protocol.ComputeOnboardingDirective{
		NodeID:        executor.ID,
		RelayRequired: relayRequired,
		RelayReason:   "edge_ingress",
		MaxRelayPaths: maxComputeRelayPaths,
	}

	if !relayRequired {
		clearedRelays, err := repository.ClearComputeEdgeAttachments(ctx, executor.ID)
		if err != nil {
			return nil, nil, nil, err
		}
		if len(clearedRelays) > 0 {
			websocket.NotifyAgentConfigChanged(ctx)
		}
		return directive, nil, nil, nil
	}

	directive.CandidateRelays = candidates
	relaysByID := make(map[uint]protocol.TunnelRelayCandidate, len(candidates))
	for _, candidate := range candidates {
		relaysByID[candidate.ID] = candidate
	}

	attachments, err := repository.ListComputeEdgeAttachmentsForNode(ctx, executor.ID)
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

// NegotiateComputeRelays grants or updates Noise attachment leases between Compute and Edge.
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
		clearedRelays, err := repository.ClearComputeEdgeAttachments(ctx, executor.ID)
		if err != nil {
			return nil, err
		}
		if len(clearedRelays) > 0 {
			websocket.NotifyAgentConfigChanged(ctx)
		}
		return &protocol.ComputeRelayNegotiateResponse{
			LeaseTTLSeconds: int64(leaseTTLSeconds),
			Attachments:     []protocol.ComputeRelayAttachmentGrant{},
		}, nil
	}
	if len(req.Desired) > maxComputeRelayPaths {
		return nil, ErrInvalidRelayRequest
	}

	rows, grants, err := buildNegotiatedRelayAttachments(executor.ID, req.Desired, existing, relaysByID, now, leaseTTLSeconds)
	if err != nil {
		return nil, err
	}
	if err := repository.ReplaceComputeEdgeAttachments(ctx, executor.ID, rows); err != nil {
		return nil, err
	}
	websocket.NotifyAgentConfigChanged(ctx)
	return &protocol.ComputeRelayNegotiateResponse{
		LeaseTTLSeconds: int64(leaseTTLSeconds),
		Attachments:     grants,
	}, nil
}

func buildNegotiatedRelayAttachments(
	executorID uint,
	desired []protocol.TunnelDesiredAttachment,
	existing []model.ComputeEdgeAttachment,
	relaysByID map[uint]protocol.TunnelRelayCandidate,
	now time.Time,
	leaseTTLSeconds int,
) ([]model.ComputeEdgeAttachment, []protocol.ComputeRelayAttachmentGrant, error) {
	existingByRelay := make(map[uint]model.ComputeEdgeAttachment, len(existing))
	for _, row := range existing {
		existingByRelay[protocol.EdgeAttachmentTargetBase+row.EdgeNodeID] = row
	}

	expiresAt := now.Add(time.Duration(leaseTTLSeconds) * time.Second)
	seenRelay := make(map[uint]struct{}, len(desired))
	rows := make([]model.ComputeEdgeAttachment, 0, len(desired))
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
		if transport != "" && transport != model.TunnelTransportNoise {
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
		row := model.ComputeEdgeAttachment{
			ComputeNodeID:  executorID,
			EdgeNodeID:     relay.ID - protocol.EdgeAttachmentTargetBase,
			ServiceName:    computeIngressServiceName(executorID, sessionToken),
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
	}
	return rows, grants, nil
}

func reuseOrGenerateRelayToken(prev model.ComputeEdgeAttachment, now time.Time) (string, error) {
	if prev.SessionToken != "" && prev.LeaseExpiresAt.After(now) {
		return prev.SessionToken, nil
	}
	return generateRandomComputeRelayToken()
}

func computeIngressServiceName(nodeID uint, token string) string {
	// A stale proof for a prior attachment must not verify the replacement.
	digest := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%s%d_%x", model.ComputeRelayServicePrefix, nodeID, digest[:12])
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
		case model.ComputePathKindLocalUnix, model.ComputePathKindEdgeIngress, model.ComputePathKindEdgeMesh:
		default:
			continue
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

func grantFromAttachment(att model.ComputeEdgeAttachment, relay protocol.TunnelRelayCandidate) protocol.ComputeRelayAttachmentGrant {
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
