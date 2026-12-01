// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package compute

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/Wavelet/internal/apps/openflare/websocket"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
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
)

// EvaluateComputeOnboarding computes whether a Compute node needs Relay fallback
// (only when at least one online Edge lacks both a usable same-host Unix socket and a usable public Direct HTTPS path).
func EvaluateComputeOnboarding(ctx context.Context, executor *model.OpenFlareNode, now time.Time) (*protocol.ComputeOnboardingDirective, error) {
	directive, _, _, err := evaluateComputeOnboardingState(ctx, executor, now)
	return directive, err
}

func evaluateComputeOnboardingState(
	ctx context.Context,
	executor *model.OpenFlareNode,
	now time.Time,
) (*protocol.ComputeOnboardingDirective, map[uint]model.TunnelRelay, []model.ComputeRelayAttachment, error) {
	if executor == nil || executor.ID == 0 {
		return nil, nil, nil, errInvalidNode
	}
	nodes, err := repository.ListOpenFlareNodes(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	obsRows, err := repository.ListComputePathObservationsForNode(ctx, executor.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	obsByKey := make(map[computeObsKey]model.ComputePathObservation, len(obsRows))
	for _, row := range obsRows {
		obsByKey[computeObsKey{
			EdgeNodeID:    row.EdgeNodeID,
			ComputeNodeID: row.ComputeNodeID,
			PathKind:      row.PathKind,
			RelayID:       row.RelayID,
		}] = row
	}

	relayRequired, relayReason := evaluateRelayNeed(executor, nodes, obsByKey, now)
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

	candidates, relaysByID, err := listEligibleComputeRelays(ctx, now)
	if err != nil {
		return nil, nil, nil, err
	}
	directive.CandidateRelays = candidates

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
	relaysByID map[uint]model.TunnelRelay,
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
			ServiceName:    RelayServiceName(executorID),
			Transport:      model.TunnelTransportNoise,
			SessionToken:   sessionToken,
			RTTMs:          int64(max(0, want.RTTMs)),
			LeaseExpiresAt: expiresAt,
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

func evaluateRelayNeed(
	executor *model.OpenFlareNode,
	nodes []model.OpenFlareNode,
	obsByKey map[computeObsKey]model.ComputePathObservation,
	now time.Time,
) (bool, string) {
	onlineEdges := 0
	coveredLocalUnix := 0
	coveredDirect := 0
	uncoveredAfterFailure := false
	executorHost := strings.TrimSpace(executor.HostFingerprint)
	hasDirect := strings.TrimSpace(executor.EffectiveComputeDirectURL()) != "" &&
		executor.HasCapability(protocol.ComputeDirectCapability)

	for i := range nodes {
		candidate := &nodes[i]
		if !isOnlineEdgeCandidate(candidate, executor.ID, now) {
			continue
		}
		onlineEdges++

		coveredKind, sawFailure := classifyEdgeCoverage(candidate, executor, executorHost, hasDirect, obsByKey, now)
		switch coveredKind {
		case model.ComputePathKindLocalUnix:
			coveredLocalUnix++
		case model.ComputePathKindDirect:
			coveredDirect++
		default:
			if sawFailure {
				uncoveredAfterFailure = true
			}
		}
	}

	if onlineEdges == 0 {
		return false, "no_online_edges"
	}
	if coveredLocalUnix+coveredDirect == onlineEdges {
		if coveredDirect == 0 && coveredLocalUnix > 0 {
			return false, "covered_by_local_unix"
		}
		return false, "covered_by_direct"
	}
	if uncoveredAfterFailure {
		return true, "direct_and_unix_unavailable"
	}
	return true, "remote_edge_requires_relay"
}

func isOnlineEdgeCandidate(candidate *model.OpenFlareNode, executorID uint, now time.Time) bool {
	if candidate == nil || candidate.ID == executorID || candidate.IsQuarantined() {
		return false
	}
	if candidate.NodeType != "" && candidate.NodeType != "edge_node" {
		return false
	}
	return candidate.LastSeenAt != nil && now.Sub(*candidate.LastSeenAt) <= onlineNodeWindow
}

func classifyEdgeCoverage(
	edge, executor *model.OpenFlareNode,
	executorHost string,
	hasDirect bool,
	obsByKey map[computeObsKey]model.ComputePathObservation,
	now time.Time,
) (coveredKind string, sawFailure bool) {
	edgeHost := strings.TrimSpace(edge.HostFingerprint)
	sameHostUnixCandidate := executorHost != "" && edgeHost == executorHost && strings.TrimSpace(executor.ComputeInvokeSocket) != ""
	unixBroken := isFreshPathFailure(obsByKey[computeObsKey{
		EdgeNodeID: edge.ID, ComputeNodeID: executor.ID, PathKind: model.ComputePathKindLocalUnix,
	}], now)
	if sameHostUnixCandidate && !unixBroken {
		return model.ComputePathKindLocalUnix, false
	}

	directBroken := isFreshPathFailure(obsByKey[computeObsKey{
		EdgeNodeID: edge.ID, ComputeNodeID: executor.ID, PathKind: model.ComputePathKindDirect,
	}], now)
	if hasDirect && !directBroken {
		return model.ComputePathKindDirect, false
	}
	return "", unixBroken || directBroken
}

func isFreshPathFailure(obs model.ComputePathObservation, now time.Time) bool {
	if obs.ID == 0 && obs.ObservedAt.IsZero() {
		return false
	}
	return now.Sub(obs.ObservedAt) <= model.ComputeObservationFreshWindow &&
		obs.DiagnosticCode != model.ComputeDiagnosticOK &&
		obs.DiagnosticCode != model.ComputeDiagnosticExecutorNotReady
}

func listEligibleComputeRelays(ctx context.Context, now time.Time) ([]protocol.TunnelRelayCandidate, map[uint]model.TunnelRelay, error) {
	relays, err := repository.ListTunnelRelays(ctx)
	if err != nil {
		return nil, nil, err
	}
	candidates := make([]protocol.TunnelRelayCandidate, 0, len(relays))
	byID := make(map[uint]model.TunnelRelay, len(relays))
	for i := range relays {
		r := relays[i]
		if !isComputeRelayEligible(&r, now) {
			continue
		}
		endpoint, err := protocol.ParseComputeEndpoint(r.ComputeGatewayURL)
		if err != nil {
			continue
		}
		port := 443
		if endpoint.Scheme == "http" {
			port = 80
		}
		if rawPort := endpoint.Port(); rawPort != "" {
			parsed, err := strconv.Atoi(rawPort)
			if err != nil || parsed <= 0 {
				continue
			}
			port = parsed
		}
		var supported []string
		_ = json.Unmarshal([]byte(r.SupportedTransportsJSON), &supported)
		if len(supported) > 0 && !slices.ContainsFunc(supported, func(t string) bool {
			return strings.EqualFold(strings.TrimSpace(t), model.TunnelTransportNoise)
		}) {
			continue
		}
		byID[r.ID] = r
		candidates = append(candidates, protocol.TunnelRelayCandidate{
			ID:                  r.ID,
			RelayID:             r.RelayID,
			PoolID:              r.PoolID,
			Name:                r.Name,
			PublicAddr:          r.PublicAddr,
			TransportPort:       r.TransportPort,
			WSPort:              r.WSPort,
			GatewayAddr:         endpoint.Hostname(),
			GatewayPort:         port,
			GatewayTLS:          endpoint.Scheme == "https",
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
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Weight != candidates[j].Weight {
			return candidates[i].Weight > candidates[j].Weight
		}
		return candidates[i].ID < candidates[j].ID
	})
	return candidates, byID, nil
}

func isComputeRelayEligible(relay *model.TunnelRelay, now time.Time) bool {
	if relay == nil || relay.Draining || relay.IsQuarantined() || strings.TrimSpace(relay.ComputeGatewayURL) == "" {
		return false
	}
	if !relay.HasCapability(protocol.ComputeIngressCapability) {
		return false
	}
	return relay.LastSeenAt != nil && now.Sub(*relay.LastSeenAt) <= onlineNodeWindow
}

func grantFromAttachment(att model.ComputeRelayAttachment, relay model.TunnelRelay) protocol.ComputeRelayAttachmentGrant {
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
		GatewayURL:     relay.ComputeGatewayURL,
		ExpiresAtUnix:  att.LeaseExpiresAt.Unix(),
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

func notifyComputeRelayTopologyChanged(ctx context.Context, relayIDs []uint, relaysByID map[uint]model.TunnelRelay) {
	seen := make(map[uint]struct{}, len(relayIDs))
	for _, relayID := range relayIDs {
		if relayID == 0 {
			continue
		}
		if _, dup := seen[relayID]; dup {
			continue
		}
		seen[relayID] = struct{}{}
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
