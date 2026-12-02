// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

// AuthenticateTunnelToken verifies an openflared tunnel access token (or wrapped oftok1_ bootstrap token).
func AuthenticateTunnelToken(ctx context.Context, rawToken string) (*model.Tunnel, error) {
	token := ExtractRawToken(rawToken, bootstrapKindTunnel)
	if token == "" {
		return nil, newValidationError(errTunnelTokenInvalid)
	}
	tun, err := repository.GetTunnelByAccessToken(ctx, token)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newValidationError(errTunnelTokenInvalid)
		}
		return nil, err
	}
	if !constantTimeTokenEqual(tun.AccessToken, token) {
		return nil, newValidationError(errTunnelTokenInvalid)
	}
	return tun, nil
}

// CheckConnectorNotRevoked rejects or reports revoked connector replicas.
func CheckConnectorNotRevoked(ctx context.Context, tunnelID uint, connectorID string) (bool, error) {
	trimmed := strings.TrimSpace(connectorID)
	if trimmed == "" {
		return false, nil
	}
	conn, err := repository.GetTunnelConnectorByConnectorID(ctx, trimmed)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if conn.TunnelID != tunnelID {
		return true, nil
	}
	return conn.IsRevoked(), nil
}

// HeartbeatConnector upserts one openflared connector replica and returns sync/revocation/update directives.
func HeartbeatConnector(ctx context.Context, tun *model.Tunnel, payload protocol.TunnelConnectorHeartbeatPayload, clientIP string) (*protocol.TunnelConnectorHeartbeatResponse, error) {
	if tun == nil {
		return nil, newNotFoundError(errTunnelNotFound)
	}
	if tun.IsQuarantined() {
		return nil, newQuarantineError(errTunnelQuarantined)
	}
	connectorID := strings.TrimSpace(payload.ConnectorID)
	if connectorID == "" {
		return nil, newValidationError(errTunnelConnectorRequired)
	}

	now := time.Now().UTC()
	existing, err := repository.GetTunnelConnectorByConnectorID(ctx, connectorID)
	if err == nil && (existing.TunnelID != tun.ID || existing.IsRevoked()) {
		return &protocol.TunnelConnectorHeartbeatResponse{
			TunnelID:          tun.ID,
			TunnelPublicID:    tun.TunnelID,
			ConnectorID:       connectorID,
			ConfigRevision:    tun.ConfigRevision,
			HeartbeatInterval: resolveTunnelHeartbeatMS(ctx),
			Revoked:           true,
			Quarantined:       true,
			QuarantineReason:  errTunnelConnectorRevoked,
		}, nil
	}

	if err := ensureConnectorCapacity(ctx, tun, connectorID, now); err != nil {
		return nil, err
	}

	relaysJSON := "[]"
	if len(payload.ConnectedRelays) > 0 {
		if encoded, err := json.Marshal(payload.ConnectedRelays); err == nil {
			relaysJSON = string(encoded)
		}
	}
	publicIP := strings.TrimSpace(payload.PublicIP)
	if publicIP == "" {
		publicIP = strings.TrimSpace(clientIP)
	}
	status := model.TunnelNodeStatusOnline
	if payload.Draining {
		status = model.TunnelNodeStatusDraining
	}
	conn := &model.TunnelConnector{
		ConnectorID:         connectorID,
		TunnelID:            tun.ID,
		Hostname:            strings.TrimSpace(payload.Hostname),
		OSArch:              strings.TrimSpace(payload.OSArch),
		PublicIP:            publicIP,
		Version:             strings.TrimSpace(payload.Version),
		EngineVersion:       strings.TrimSpace(payload.EngineVersion),
		ContractVersion:     payload.ContractVersion,
		CapabilitiesJSON:    encodeJSONStringSlice(payload.Capabilities),
		AppliedRevision:     payload.AppliedRevision,
		Status:              status,
		LastError:           strings.TrimSpace(payload.LastError),
		ConnectedRelaysJSON: relaysJSON,
		Draining:            payload.Draining,
		LastSeenAt:          &now,
	}
	if err := repository.UpsertTunnelConnector(ctx, conn, true); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newQuarantineError(errTunnelConnectorRevoked)
		}
		logger.ErrorF(ctx, "upsert tunnel connector failed: tunnel_id=%d connector_id=%s err=%v", tun.ID, connectorID, err)
		return nil, err
	}

	if tun.UpdateRequested && strings.TrimSpace(payload.AppliedUpdateTag) != "" &&
		strings.TrimSpace(payload.AppliedUpdateTag) == strings.TrimSpace(tun.UpdateTag) {
		_ = repository.UpdateTunnelColumns(ctx, tun, map[string]any{colTunnelUpdateRequested: false})
		tun.UpdateRequested = false
	}

	return &protocol.TunnelConnectorHeartbeatResponse{
		TunnelID:          tun.ID,
		TunnelPublicID:    tun.TunnelID,
		ConnectorID:       connectorID,
		ConfigRevision:    tun.ConfigRevision,
		HeartbeatInterval: resolveTunnelHeartbeatMS(ctx),
		ForceSync:         payload.AppliedRevision < tun.ConfigRevision,
		Disabled:          !tun.Enabled,
		Quarantined:       tun.IsQuarantined(),
		QuarantineReason:  tun.QuarantineReason,
		UpdateSettings:    buildTunnelUpdateSettings(ctx, tun.AutoUpdateEnabled, tun.UpdateRequested, tun.UpdateChannel, tun.UpdateTag),
	}, nil
}

// GetConnectorConfig returns candidate relays in the tunnel's pool, existing grants, CIDR policy, and routes.
func GetConnectorConfig(ctx context.Context, tun *model.Tunnel, connectorID string, edgeSupported bool) (*protocol.TunnelConnectorConfigResponse, error) {
	if tun == nil {
		return nil, newNotFoundError(errTunnelNotFound)
	}
	if tun.IsQuarantined() {
		return nil, newQuarantineError(errTunnelQuarantined)
	}
	if revoked, err := CheckConnectorNotRevoked(ctx, tun.ID, connectorID); err != nil {
		return nil, err
	} else if revoked {
		return nil, newQuarantineError(errTunnelConnectorRevoked)
	}

	var candidateViews []protocol.TunnelRelayCandidate
	var err error
	native := tun.RegionID != nil && edgeSupported
	if native {
		candidateViews, err = connectorEdgeCandidates(ctx, tun, time.Now().UTC())
	} else if tun.RegionID == nil || tun.PoolID != 0 {
		candidateViews, err = connectorRelayCandidates(ctx, tun)
	}
	if candidateViews == nil {
		candidateViews = []protocol.TunnelRelayCandidate{}
	}
	if err != nil {
		return nil, err
	}
	grantViews, err := connectorAttachmentGrants(ctx, tun, connectorID, candidateViews)
	if err != nil {
		return nil, err
	}
	if native && tun.PoolID != 0 {
		candidateViews, grantViews, err = keepLegacyConnectorGrants(ctx, tun, connectorID, candidateViews, grantViews)
		if err != nil {
			return nil, err
		}
	}
	config, err := buildConnectorConfig(ctx, tun, candidateViews, grantViews, native)
	if err == nil && native {
		config.EdgeIngress = true
		config.PreferredTransport = model.TunnelTransportNoise
		config.FallbackTransports = []string{model.TunnelTransportNoise}
	}
	return config, err
}

func keepLegacyConnectorGrants(ctx context.Context, tun *model.Tunnel, connectorID string, candidates []protocol.TunnelRelayCandidate, grants []protocol.TunnelConnectorAttachmentGrant) ([]protocol.TunnelRelayCandidate, []protocol.TunnelConnectorAttachmentGrant, error) {
	if slices.ContainsFunc(grants, func(grant protocol.TunnelConnectorAttachmentGrant) bool {
		return grant.State == model.TunnelAttachmentStateActive
	}) {
		return candidates, grants, nil
	}
	legacy, err := connectorRelayCandidates(ctx, tun)
	if err != nil {
		return nil, nil, err
	}
	kept, err := connectorAttachmentGrants(ctx, tun, connectorID, legacy)
	if err != nil {
		return nil, nil, err
	}
	for _, candidate := range legacy {
		if slices.ContainsFunc(kept, func(grant protocol.TunnelConnectorAttachmentGrant) bool { return grant.RelayID == candidate.ID }) {
			candidates = append(candidates, candidate)
		}
	}
	return candidates, append(grants, kept...), nil
}

func connectorRelayCandidates(ctx context.Context, tun *model.Tunnel) ([]protocol.TunnelRelayCandidate, error) {
	now := time.Now().UTC()
	minSeenAt := now.Add(-resolveRelayOfflineWindow(ctx))
	candidates, err := repository.ListAvailableRelaysByPool(ctx, tun.PoolID, minSeenAt)
	if err != nil {
		return nil, err
	}
	candidateViews := make([]protocol.TunnelRelayCandidate, 0, len(candidates))
	for i := range candidates {
		r := candidates[i]
		gatewayAddr := strings.TrimSpace(r.GatewayAddr)
		if gatewayAddr == "" {
			gatewayAddr = r.PublicAddr
		}
		gatewayPort, gatewayTLS := r.GatewayPort, r.GatewayTLS
		candidateViews = append(candidateViews, protocol.TunnelRelayCandidate{
			ID:                  r.ID,
			RelayID:             r.RelayID,
			PoolID:              r.PoolID,
			Name:                r.Name,
			PublicAddr:          r.PublicAddr,
			TransportPort:       r.TransportPort,
			WSPort:              r.WSPort,
			GatewayAddr:         gatewayAddr,
			GatewayPort:         gatewayPort,
			GatewayTLS:          gatewayTLS,
			HealthPath:          protocol.RelayHealthPath,
			SupportedTransports: decodeJSONStringSlice(ctx, r.SupportedTransportsJSON),
			NoisePublicKey:      r.NoisePublicKey,
			GeoName:             r.GeoName,
			GeoLatitude:         cloneCoordinate(r.GeoLatitude),
			GeoLongitude:        cloneCoordinate(r.GeoLongitude),
			ZoneTag:             r.ZoneTag,
			Weight:              r.Weight,
			Draining:            r.Draining,
		})
	}

	return candidateViews, nil
}

func connectorAttachmentGrants(ctx context.Context, tun *model.Tunnel, connectorID string, candidates []protocol.TunnelRelayCandidate) ([]protocol.TunnelConnectorAttachmentGrant, error) {
	publicIDs := make(map[uint]string, len(candidates))
	for _, candidate := range candidates {
		publicIDs[candidate.ID] = candidate.RelayID
	}
	grantViews := make([]protocol.TunnelConnectorAttachmentGrant, 0)
	if trimmedID := strings.TrimSpace(connectorID); trimmedID != "" {
		existing, err := repository.ListTunnelAttachments(ctx, tun.ID, 0, trimmedID)
		if err != nil {
			return nil, err
		}
		for _, att := range existing {
			target := attachmentTarget(att)
			if att.State == model.TunnelAttachmentStateStale || publicIDs[target] == "" ||
				(att.EdgeNodeID != 0 && (att.LeaseExpiresAt == nil || !att.LeaseExpiresAt.After(time.Now()))) {
				continue
			}
			var expiresUnix int64
			if att.LeaseExpiresAt != nil {
				expiresUnix = att.LeaseExpiresAt.Unix()
			}
			grantViews = append(grantViews, protocol.TunnelConnectorAttachmentGrant{
				RelayID:            target,
				RelayPublicID:      publicIDs[target],
				ServiceName:        att.ServiceName,
				SessionToken:       att.SessionToken,
				Transport:          att.Transport,
				State:              att.State,
				LeaseExpiresAtUnix: expiresUnix,
			})
		}
	}
	return grantViews, nil
}

func buildConnectorConfig(ctx context.Context, tun *model.Tunnel, candidateViews []protocol.TunnelRelayCandidate, grantViews []protocol.TunnelConnectorAttachmentGrant, native bool) (*protocol.TunnelConnectorConfigResponse, error) {
	routes, err := repository.ListEnabledProxyRoutesByTunnelID(ctx, tun.ID)
	if err != nil {
		return nil, err
	}
	httpRules := make([]protocol.TunnelHTTPRouteRule, 0, len(routes))
	for _, r := range routes {
		domains := make([]string, 0, len(r.ZoneDomains))
		for _, zd := range r.ZoneDomains {
			domains = append(domains, zd.Domain)
		}
		proto := strings.TrimSpace(r.TunnelTargetProtocol)
		if proto == "" {
			proto = "http"
		}
		httpRules = append(httpRules, protocol.TunnelHTTPRouteRule{
			RouteID:        r.ID,
			SiteName:       r.SiteName,
			Domains:        domains,
			TargetAddr:     r.TunnelTargetAddr,
			TargetProtocol: proto,
			OriginHost:     r.OriginHost,
			OptionsJSON:    r.TunnelOptionsJSON,
		})
	}

	l4Rows, err := repository.ListTunnelServices(ctx, tun.ID, 0)
	if err != nil {
		return nil, err
	}
	l4Rules := make([]protocol.TunnelL4ServiceRule, 0, len(l4Rows))
	for _, svc := range l4Rows {
		if !svc.Enabled {
			continue
		}
		target := svc.RelayID
		if native && svc.EdgeNodeID != 0 {
			target = edgeTunnelTargetBase + svc.EdgeNodeID
		}
		l4Rules = append(l4Rules, protocol.TunnelL4ServiceRule{
			ID:          svc.ID,
			Name:        svc.Name,
			ServiceType: svc.ServiceType,
			RelayID:     target,
			ListenPort:  svc.ListenPort,
			TargetAddr:  svc.TargetAddr,
			OptionsJSON: svc.OptionsJSON,
		})
	}

	return &protocol.TunnelConnectorConfigResponse{
		TunnelID:           tun.ID,
		TunnelPublicID:     tun.TunnelID,
		Name:               tun.Name,
		ConfigRevision:     tun.ConfigRevision,
		Enabled:            tun.Enabled,
		PoolID:             tun.PoolID,
		HARelayCount:       tun.HARelayCount,
		PreferredTransport: tun.PreferredTransport,
		FallbackTransports: decodeJSONStringSlice(ctx, tun.FallbackTransportsJSON),
		ClientProxyURL:     tun.ClientProxyURL,
		AllowedTargetCIDRs: decodeJSONStringSlice(ctx, tun.AllowedTargetCIDRsJSON),
		BlockedTargetCIDRs: decodeJSONStringSlice(ctx, tun.BlockedTargetCIDRsJSON),
		CandidateRelays:    candidateViews,
		Attachments:        grantViews,
		Routes:             httpRules,
		Services:           l4Rules,
	}, nil
}

// NegotiateConnectorAttachments reconciles a connector's closest-K probed relays, reusing existing
// session tokens to prevent unnecessary Rathole tunnel restarts during lease renewals.
func NegotiateConnectorAttachments(
	ctx context.Context,
	tun *model.Tunnel,
	req protocol.TunnelNegotiateAttachmentsRequest,
	clientIP string,
) (*protocol.TunnelNegotiateAttachmentsResponse, error) {
	connectorID, err := validateNegotiateAttachmentsInput(ctx, tun, req)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if err := ensureConnectorCapacity(ctx, tun, connectorID, now); err != nil {
		return nil, err
	}

	if err := upsertNegotiatingConnector(ctx, tun.ID, connectorID, req, clientIP, now); err != nil {
		return nil, err
	}

	existing, err := repository.ListTunnelAttachments(ctx, tun.ID, 0, connectorID)
	if err != nil {
		return nil, err
	}
	existingByRelay := make(map[uint]model.TunnelAttachment, len(existing))
	for _, att := range existing {
		existingByRelay[attachmentTarget(att)] = att
	}

	edgeCandidates, err := edgeAttachmentCandidates(ctx, tun, req, now)
	if err != nil {
		return nil, err
	}

	leaseTTLSeconds := resolveTunnelLeaseTTLSeconds(ctx)
	expiresAt := now.Add(time.Duration(leaseTTLSeconds) * time.Second)
	desiredRows := make([]model.TunnelAttachment, 0, len(req.Desired))
	grants := make([]protocol.TunnelConnectorAttachmentGrant, 0, len(req.Desired))
	seenRelays := make(map[uint]struct{}, len(req.Desired))
	wakeRelayIDs := make([]string, 0, len(req.Desired))

	for _, want := range req.Desired {
		if want.RelayID == 0 {
			return nil, newValidationError(errTunnelDesiredRelaysInvalid)
		}
		if _, dup := seenRelays[want.RelayID]; dup {
			continue
		}
		seenRelays[want.RelayID] = struct{}{}

		if edgeCandidates != nil {
			candidate, eligible := edgeCandidates[want.RelayID]
			if !eligible {
				return nil, newValidationError(errTunnelRelayNotInPool)
			}
			row, grant, err := negotiateEdgeAttachment(tun, connectorID, candidate, want, existingByRelay, expiresAt)
			if err != nil {
				return nil, err
			}
			row.PrimaryLink = len(desiredRows) == 0
			desiredRows = append(desiredRows, row)
			grants = append(grants, grant)
			continue
		}
		if want.RelayID >= edgeTunnelTargetBase || (tun.RegionID != nil && tun.PoolID == 0) {
			return nil, newValidationError(errTunnelRelayNotInPool)
		}
		row, grant, relayPublicID, err := negotiateSingleRelayAttachment(ctx, tun, connectorID, want, existingByRelay, expiresAt)
		if err != nil {
			return nil, err
		}
		desiredRows = append(desiredRows, row)
		grants = append(grants, grant)
		wakeRelayIDs = append(wakeRelayIDs, relayPublicID)
	}

	if err := repository.ReconcileConnectorAttachments(ctx, connectorID, desiredRows); err != nil {
		return nil, err
	}

	wakeAffectedRelays(ctx, existingByRelay, seenRelays, wakeRelayIDs)
	if edgeCandidates != nil {
		websocket.NotifyAgentConfigChanged(ctx)
	}

	return &protocol.TunnelNegotiateAttachmentsResponse{
		TunnelID:        tun.ID,
		ConfigRevision:  tun.ConfigRevision,
		LeaseTTLSeconds: leaseTTLSeconds,
		Attachments:     grants,
	}, nil
}

func edgeAttachmentCandidates(ctx context.Context, tun *model.Tunnel, req protocol.TunnelNegotiateAttachmentsRequest, now time.Time) (map[uint]protocol.TunnelRelayCandidate, error) {
	if tun.RegionID == nil || !slices.Contains(req.Capabilities, protocol.TunnelIngressCapability) {
		return nil, nil
	}
	if len(req.Desired) > tun.HARelayCount {
		return nil, newValidationError(errTunnelDesiredRelaysInvalid)
	}
	candidates, err := connectorEdgeCandidates(ctx, tun, now)
	if err != nil {
		return nil, err
	}
	result := make(map[uint]protocol.TunnelRelayCandidate, len(candidates))
	for _, candidate := range candidates {
		result[candidate.ID] = candidate
	}
	return result, nil
}

func validateNegotiateAttachmentsInput(
	ctx context.Context,
	tun *model.Tunnel,
	req protocol.TunnelNegotiateAttachmentsRequest,
) (string, error) {
	if tun == nil {
		return "", newNotFoundError(errTunnelNotFound)
	}
	if tun.IsQuarantined() {
		return "", newQuarantineError(errTunnelQuarantined)
	}
	if !tun.Enabled {
		return "", newValidationError(errTunnelDisabled)
	}
	connectorID := strings.TrimSpace(req.ConnectorID)
	if connectorID == "" {
		return "", newValidationError(errTunnelConnectorRequired)
	}
	revoked, err := CheckConnectorNotRevoked(ctx, tun.ID, connectorID)
	if err != nil {
		return "", err
	}
	if revoked {
		return "", newQuarantineError(errTunnelConnectorRevoked)
	}
	if len(req.Desired) == 0 {
		return "", newValidationError(errTunnelDesiredRelaysInvalid)
	}
	return connectorID, nil
}

func upsertNegotiatingConnector(
	ctx context.Context,
	tunnelID uint,
	connectorID string,
	req protocol.TunnelNegotiateAttachmentsRequest,
	clientIP string,
	now time.Time,
) error {
	publicIP := strings.TrimSpace(req.PublicIP)
	if publicIP == "" {
		publicIP = strings.TrimSpace(clientIP)
	}
	err := repository.UpsertTunnelConnector(ctx, &model.TunnelConnector{
		ConnectorID:      connectorID,
		TunnelID:         tunnelID,
		Hostname:         strings.TrimSpace(req.Hostname),
		OSArch:           strings.TrimSpace(req.OSArch),
		PublicIP:         publicIP,
		Version:          strings.TrimSpace(req.Version),
		EngineVersion:    strings.TrimSpace(req.EngineVersion),
		ContractVersion:  req.ContractVersion,
		CapabilitiesJSON: encodeJSONStringSlice(req.Capabilities),
		Status:           model.TunnelNodeStatusOnline,
		LastSeenAt:       &now,
	}, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return newQuarantineError(errTunnelConnectorRevoked)
	}
	return err
}

func negotiateSingleRelayAttachment(
	ctx context.Context,
	tun *model.Tunnel,
	connectorID string,
	want protocol.TunnelDesiredAttachment,
	existingByRelay map[uint]model.TunnelAttachment,
	expiresAt time.Time,
) (model.TunnelAttachment, protocol.TunnelConnectorAttachmentGrant, string, error) {
	relay, err := repository.GetTunnelRelayByID(ctx, want.RelayID)
	if err != nil || relay.IsQuarantined() || relay.Draining || (tun.PoolID > 0 && relay.PoolID != tun.PoolID) {
		return model.TunnelAttachment{}, protocol.TunnelConnectorAttachmentGrant{}, "", newValidationError(errTunnelRelayNotInPool)
	}

	transport := strings.ToLower(strings.TrimSpace(want.Transport))
	if transport == "" {
		transport = model.TunnelTransportNoise
	}
	supported := decodeJSONStringSlice(ctx, relay.SupportedTransportsJSON)
	if !slices.Contains(supported, transport) {
		return model.TunnelAttachment{}, protocol.TunnelConnectorAttachmentGrant{}, "", newValidationError(errRelayTransportsInvalid)
	}

	prev, hasPrev := existingByRelay[relay.ID]
	sessionToken, state, err := resolveAttachmentSession(prev, hasPrev)
	if err != nil {
		return model.TunnelAttachment{}, protocol.TunnelConnectorAttachmentGrant{}, "", err
	}
	serviceName := fmt.Sprintf("http_t%d_%s", tun.ID, sanitizeConnectorToken(connectorID))

	row := model.TunnelAttachment{
		TunnelID:       tun.ID,
		ConnectorID:    connectorID,
		RelayID:        relay.ID,
		ServiceName:    serviceName,
		SessionToken:   sessionToken,
		Transport:      transport,
		State:          state,
		RTTMs:          max(0, want.RTTMs),
		LeaseExpiresAt: &expiresAt,
	}
	if state == model.TunnelAttachmentStateActive {
		row.RelayVerifiedAt = prev.RelayVerifiedAt
	}
	grant := protocol.TunnelConnectorAttachmentGrant{
		RelayID:            relay.ID,
		RelayPublicID:      relay.RelayID,
		ServiceName:        serviceName,
		SessionToken:       sessionToken,
		Transport:          transport,
		State:              state,
		LeaseExpiresAtUnix: expiresAt.Unix(),
	}
	return row, grant, relay.RelayID, nil
}

func resolveAttachmentSession(prev model.TunnelAttachment, hasPrev bool) (string, string, error) {
	if hasPrev && prev.SessionToken != "" && prev.State != model.TunnelAttachmentStateStale {
		state := model.TunnelAttachmentStateConnecting
		if prev.State == model.TunnelAttachmentStateActive {
			state = model.TunnelAttachmentStateActive
		}
		return prev.SessionToken, state, nil
	}
	sessionToken, err := GenerateRandomToken("ses_", sessionTokenBytes)
	if err != nil {
		return "", "", err
	}
	return sessionToken, model.TunnelAttachmentStateConnecting, nil
}

func wakeAffectedRelays(
	ctx context.Context,
	existingByRelay map[uint]model.TunnelAttachment,
	seenRelays map[uint]struct{},
	wakeRelayIDs []string,
) {
	// Also wake previously attached relays that are now transitioning to draining.
	for relayID, attachment := range existingByRelay {
		if attachment.EdgeNodeID != 0 {
			continue
		}
		if _, kept := seenRelays[relayID]; !kept {
			if prevRelay, err := repository.GetTunnelRelayByID(ctx, relayID); err == nil {
				wakeRelayIDs = append(wakeRelayIDs, prevRelay.RelayID)
			}
		}
	}

	woken := make(map[string]struct{}, len(wakeRelayIDs))
	for _, rid := range wakeRelayIDs {
		if rid == "" {
			continue
		}
		if _, ok := woken[rid]; ok {
			continue
		}
		woken[rid] = struct{}{}
		websocket.NotifyTunnelRelayChanged(ctx, rid)
	}
}

func ensureConnectorCapacity(ctx context.Context, tun *model.Tunnel, connectorID string, now time.Time) error {
	if tun.MaxConnectors <= 0 {
		return nil
	}
	minSeen := now.Add(-resolveRelayOfflineWindow(ctx))
	count, err := repository.CountActiveTunnelConnectors(ctx, tun.ID, minSeen, connectorID)
	if err != nil {
		return err
	}
	if int(count) >= tun.MaxConnectors {
		return newConflictError(errTunnelConnectorLimitHit)
	}
	return nil
}

func sanitizeConnectorToken(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	cleaned := b.String()
	if len(cleaned) > maxSanitizedConnectorTokenLen {
		return cleaned[:maxSanitizedConnectorTokenLen]
	}
	if cleaned == "" {
		return "conn"
	}
	return cleaned
}
