// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

// AuthenticateRelayToken verifies an openflare-relay access token.
func AuthenticateRelayToken(ctx context.Context, rawToken string) (*model.TunnelRelay, error) {
	token := ExtractRawToken(rawToken, bootstrapKindRelay)
	if token == "" {
		return nil, newValidationError(errRelayTokenInvalid)
	}
	relay, err := repository.GetTunnelRelayByAccessToken(ctx, token)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newValidationError(errRelayTokenInvalid)
		}
		return nil, err
	}
	if !constantTimeTokenEqual(relay.AccessToken, token) {
		return nil, newValidationError(errRelayTokenInvalid)
	}
	return relay, nil
}

// ValidateRelayDiscoveryToken verifies the global relay discovery bootstrap token.
func ValidateRelayDiscoveryToken(ctx context.Context, rawToken string) (string, error) {
	token := ExtractRawToken(rawToken, bootstrapKindRelay)
	if token == "" {
		return "", newValidationError(errRelayDiscoveryTokenInvalid)
	}
	sc, err := repository.GetSystemConfigByKey(ctx, model.ConfigKeyRelayDiscoveryToken)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", newValidationError(errRelayDiscoveryTokenInvalid)
		}
		return "", err
	}
	if strings.TrimSpace(sc.Value) == "" {
		return "", newValidationError(errRelayDiscoveryTokenInvalid)
	}
	if !constantTimeTokenEqual(strings.TrimSpace(sc.Value), token) {
		return "", newValidationError(errRelayDiscoveryTokenInvalid)
	}
	return token, nil
}

// RegisterRelay handles both idempotent discovery bootstrap registration and access-token re-registration.
func RegisterRelay(ctx context.Context, authRelay *model.TunnelRelay, req protocol.RelayRegisterRequest, clientIP string) (*protocol.RelayRegisterResponse, error) {
	if authRelay != nil {
		return reregisterExistingRelay(ctx, authRelay, req)
	}
	candidate, err := buildDiscoveryRelayCandidate(ctx, req, clientIP)
	if err != nil {
		return nil, err
	}
	persisted, err := repository.CreateOrGetDiscoveryTunnelRelay(ctx, candidate)
	if err != nil {
		return nil, err
	}
	if persisted.IsQuarantined() {
		return nil, newQuarantineError(errRelayQuarantined)
	}
	websocket.NotifyTunnelPoolsChanged(ctx)
	return relayRegisterResponseFromModel(persisted), nil
}

func reregisterExistingRelay(ctx context.Context, authRelay *model.TunnelRelay, req protocol.RelayRegisterRequest) (*protocol.RelayRegisterResponse, error) {
	if authRelay.IsQuarantined() {
		return nil, newQuarantineError(errRelayQuarantined)
	}
	if req.NoisePublicKey == "" && authRelay.NoisePrivateKey == "" {
		priv, pub, err := GenerateNoiseKeypair()
		if err == nil {
			authRelay.NoisePrivateKey = priv
			authRelay.NoisePublicKey = pub
			_ = repository.UpdateTunnelRelayColumns(ctx, authRelay, map[string]any{
				"noise_private_key": priv,
				"noise_public_key":  pub,
			})
		}
	}
	return relayRegisterResponseFromModel(authRelay), nil
}

func buildDiscoveryRelayCandidate(ctx context.Context, req protocol.RelayRegisterRequest, clientIP string) (*model.TunnelRelay, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, newValidationError(errRelayNameRequired)
	}
	publicAddr := strings.TrimSpace(req.PublicAddr)
	if publicAddr == "" {
		publicAddr = strings.TrimSpace(clientIP)
	}
	if publicAddr == "" {
		return nil, newValidationError(errRelayPublicAddrRequired)
	}
	poolID, err := resolvePoolIDForMutation(ctx, 0, req.PoolKey)
	if err != nil {
		return nil, err
	}
	transportPort, wsPort, gatewayPort, err := validateRelayPorts(req.TransportPort, req.WSPort, req.GatewayPort)
	if err != nil {
		return nil, err
	}
	transports, err := normalizeRelayTransports(req.SupportedTransports)
	if err != nil {
		return nil, err
	}
	relayID, accessToken, gatewaySecret, privKey, pubKey, err := initRelayCredentials(req)
	if err != nil {
		return nil, err
	}
	weight := req.Weight
	if weight <= 0 {
		weight = defaultRelayWeight
	}
	metaJSON, err := encodeJSONObject(req.Metadata)
	if err != nil {
		metaJSON = "{}"
	}
	now := time.Now().UTC()

	candidate := &model.TunnelRelay{
		RelayID:                 relayID,
		PoolID:                  poolID,
		Name:                    name,
		AccessToken:             accessToken,
		PublicAddr:              publicAddr,
		IPManualOverride:        strings.TrimSpace(req.PublicAddr) != "",
		TransportPort:           transportPort,
		WSPort:                  wsPort,
		GatewayAddr:             strings.TrimSpace(req.GatewayAddr),
		GatewayPort:             gatewayPort,
		GatewayTLS:              req.GatewayTLS,
		GatewaySecret:           gatewaySecret,
		SupportedTransportsJSON: encodeJSONStringSlice(transports),
		NoisePrivateKey:         privKey,
		NoisePublicKey:          pubKey,
		GeoName:                 strings.TrimSpace(req.GeoName),
		GeoLatitude:             cloneCoordinate(req.GeoLatitude),
		GeoLongitude:            cloneCoordinate(req.GeoLongitude),
		GeoManualOverride:       strings.TrimSpace(req.GeoName) != "" || (req.GeoLatitude != nil && req.GeoLongitude != nil),
		ZoneTag:                 strings.TrimSpace(req.ZoneTag),
		ColocatedEdgeNodeID:     strings.TrimSpace(req.ColocatedEdgeNodeID),
		Weight:                  weight,
		Status:                  model.TunnelNodeStatusOnline,
		RuntimeStatus:           "healthy",
		Version:                 strings.TrimSpace(req.Version),
		EngineVersion:           strings.TrimSpace(req.EngineVersion),
		ContractVersion:         req.ContractVersion,
		CapabilitiesJSON:        encodeJSONStringSlice(req.Capabilities),
		LastSeenAt:              &now,
		MetadataJSON:            metaJSON,
	}
	applyRelayGeo(ctx, candidate, publicAddr)
	return candidate, nil
}

func initRelayCredentials(req protocol.RelayRegisterRequest) (relayID, accessToken, gatewaySecret, privKey, pubKey string, err error) {
	relayID = strings.TrimSpace(req.RelayID)
	if relayID == "" {
		relayID, err = GenerateRandomToken("relay-", tunnelIDTokenBytes)
		if err != nil {
			return "", "", "", "", "", err
		}
	}
	accessToken, err = GenerateRandomToken("rly_", tunnelSecretTokenBytes)
	if err != nil {
		return "", "", "", "", "", err
	}
	gatewaySecret, err = GenerateRandomToken("gws_", tunnelSecretTokenBytes)
	if err != nil {
		return "", "", "", "", "", err
	}
	privKey, pubKey, err = GenerateNoiseKeypair()
	if err != nil {
		return "", "", "", "", "", err
	}
	if strings.TrimSpace(req.NoisePublicKey) != "" {
		pubKey = strings.TrimSpace(req.NoisePublicKey)
		privKey = ""
	}
	return relayID, accessToken, gatewaySecret, privKey, pubKey, nil
}

func relayRegisterResponseFromModel(relay *model.TunnelRelay) *protocol.RelayRegisterResponse {
	return &protocol.RelayRegisterResponse{
		ID:              relay.ID,
		RelayID:         relay.RelayID,
		PoolID:          relay.PoolID,
		AccessToken:     relay.AccessToken,
		PublicAddr:      relay.PublicAddr,
		GatewaySecret:   relay.GatewaySecret,
		NoisePrivateKey: relay.NoisePrivateKey,
		NoisePublicKey:  relay.NoisePublicKey,
	}
}

// HeartbeatRelay records relay metrics & verified Rathole sessions and refreshes attachment leases.
func HeartbeatRelay(ctx context.Context, relay *model.TunnelRelay, payload protocol.RelayHeartbeatPayload, clientIP string) (*protocol.RelayHeartbeatResponse, error) {
	if relay == nil {
		return nil, newNotFoundError(errRelayNotFound)
	}
	if relay.IsQuarantined() {
		return nil, newQuarantineError(errRelayQuarantined)
	}
	now := time.Now().UTC()
	hbMs := resolveTunnelHeartbeatMS(ctx)
	leaseTTLSeconds := resolveTunnelLeaseTTLSeconds(ctx)
	leaseTTL := time.Duration(leaseTTLSeconds) * time.Second

	changes := buildRelayHeartbeatChanges(ctx, relay, payload, clientIP, now)
	if err := repository.UpdateTunnelRelayColumns(ctx, relay, changes); err != nil {
		logger.ErrorF(ctx, "update relay heartbeat failed: relay_id=%s err=%v", relay.RelayID, err)
		return nil, err
	}

	proofs, computeProofs := collectVerifiedAttachmentProofs(payload.VerifiedAttachments)
	routingChanged, err := repository.ReconcileRelayVerifiedAttachments(ctx, relay.ID, proofs, now, leaseTTL)
	if err != nil {
		logger.ErrorF(ctx, "reconcile relay verified attachments failed: relay_id=%s err=%v", relay.RelayID, err)
		return nil, err
	}
	computeChanged, err := repository.UpdateRelayHeartbeatComputeStates(ctx, relay.ID, now, computeProofs)
	if err != nil {
		logger.ErrorF(ctx, "reconcile compute relay attachments failed: relay_id=%s err=%v", relay.RelayID, err)
		return nil, err
	}
	if routingChanged || computeChanged {
		websocket.NotifyAgentConfigChanged(ctx)
	}

	return &protocol.RelayHeartbeatResponse{
		RelayID:           relay.RelayID,
		PoolID:            relay.PoolID,
		HeartbeatInterval: hbMs,
		LeaseTTLSeconds:   leaseTTLSeconds,
		Draining:          relay.Draining,
		Quarantined:       relay.IsQuarantined(),
		QuarantineReason:  relay.QuarantineReason,
		ForceSync:         routingChanged || computeChanged,
		UpdateSettings:    buildTunnelUpdateSettings(ctx, relay.AutoUpdateEnabled, relay.UpdateRequested, relay.UpdateChannel, relay.UpdateTag),
	}, nil
}

func buildRelayHeartbeatChanges(ctx context.Context, relay *model.TunnelRelay, payload protocol.RelayHeartbeatPayload, clientIP string, now time.Time) map[string]any {
	changes := map[string]any{
		colTunnelStatus:        model.TunnelNodeStatusOnline,
		"last_seen_at":         &now,
		"active_connectors":    payload.ActiveConnectors,
		"active_streams":       payload.ActiveStreams,
		"cpu_usage_percent":    payload.CPUUsagePercent,
		"memory_usage_percent": payload.MemoryUsagePercent,
		"last_error":           strings.TrimSpace(payload.LastError),
	}
	if v := strings.TrimSpace(payload.Version); v != "" {
		changes["version"] = v
	}
	if ev := strings.TrimSpace(payload.EngineVersion); ev != "" {
		changes["engine_version"] = ev
	}
	if payload.ContractVersion > 0 {
		changes["contract_version"] = payload.ContractVersion
	}
	if payload.Capabilities != nil {
		changes["capabilities_json"] = encodeJSONStringSlice(payload.Capabilities)
	}
	if rs := strings.TrimSpace(payload.RuntimeStatus); rs != "" {
		changes["runtime_status"] = rs
	}
	applyRelayHeartbeatNetworkChanges(ctx, relay, payload, clientIP, changes)
	if relay.UpdateRequested && strings.TrimSpace(payload.AppliedUpdateTag) != "" &&
		strings.TrimSpace(payload.AppliedUpdateTag) == strings.TrimSpace(relay.UpdateTag) {
		changes[colTunnelUpdateRequested] = false
		relay.UpdateRequested = false
	}
	return changes
}

func applyRelayHeartbeatNetworkChanges(ctx context.Context, relay *model.TunnelRelay, payload protocol.RelayHeartbeatPayload, clientIP string, changes map[string]any) {
	resolveAutoPublicAddr(ctx, relay, payload.PublicAddr, clientIP, changes)
	if payload.TransportPort > 0 && payload.TransportPort <= maxTCPUDPPort && payload.TransportPort != relay.TransportPort {
		changes["transport_port"] = payload.TransportPort
	}
	if payload.WSPort >= 0 && payload.WSPort <= maxTCPUDPPort && payload.WSPort != relay.WSPort {
		changes["ws_port"] = payload.WSPort
	}
	if payload.GatewayPort > 0 && payload.GatewayPort <= maxTCPUDPPort && payload.GatewayPort != relay.GatewayPort {
		changes["gateway_port"] = payload.GatewayPort
	}
	if payload.GatewayTLS != nil {
		changes["gateway_tls"] = *payload.GatewayTLS
	}
	if ga := strings.TrimSpace(payload.GatewayAddr); ga != "" {
		changes["gateway_addr"] = ga
	}
	if len(payload.SupportedTransports) > 0 {
		if normalized, err := normalizeRelayTransports(payload.SupportedTransports); err == nil {
			changes["supported_transports_json"] = encodeJSONStringSlice(normalized)
		}
	}
}

func resolveAutoPublicAddr(ctx context.Context, relay *model.TunnelRelay, payloadAddr, clientIP string, changes map[string]any) {
	if relay.IPManualOverride {
		return
	}
	reportedAddr := strings.TrimSpace(payloadAddr)
	if reportedAddr == "" {
		reportedAddr = strings.TrimSpace(clientIP)
	}
	if reportedAddr == "" || reportedAddr == relay.PublicAddr {
		return
	}
	changes["public_addr"] = reportedAddr
	relay.PublicAddr = reportedAddr
	applyRelayGeo(ctx, relay, reportedAddr)
	changes["geo_name"] = relay.GeoName
	changes["geo_latitude"] = relay.GeoLatitude
	changes["geo_longitude"] = relay.GeoLongitude
}

func collectVerifiedAttachmentProofs(items []protocol.RelayVerifiedAttachment) ([]repository.VerifiedAttachmentProof, map[string]struct{ RTTMs, ActiveStreams int64 }) {
	proofs := make([]repository.VerifiedAttachmentProof, 0, len(items))
	computeProofs := make(map[string]struct{ RTTMs, ActiveStreams int64 })
	for _, item := range items {
		serviceName := strings.TrimSpace(item.ServiceName)
		connectorID := strings.TrimSpace(item.ConnectorID)
		if strings.HasPrefix(serviceName, model.ComputeRelayServicePrefix) || strings.HasPrefix(connectorID, "compute:") {
			if serviceName != "" {
				computeProofs[serviceName] = struct{ RTTMs, ActiveStreams int64 }{
					RTTMs:         int64(item.RTTMs),
					ActiveStreams: int64(item.ActiveStreams),
				}
			}
			continue
		}
		if connectorID == "" {
			continue
		}
		proofs = append(proofs, repository.VerifiedAttachmentProof{
			ConnectorID:   connectorID,
			ServiceName:   serviceName,
			RTTMs:         item.RTTMs,
			ActiveStreams: item.ActiveStreams,
		})
	}
	return proofs, computeProofs
}

// GetRelayRuntimeConfig compiles the authoritative Rathole server + HTTP gateway spec for a relay PoP.
func GetRelayRuntimeConfig(ctx context.Context, relay *model.TunnelRelay, computeSupported bool) (*protocol.RelayRuntimeConfigResponse, error) {
	if relay == nil {
		return nil, newNotFoundError(errRelayNotFound)
	}
	if relay.IsQuarantined() {
		return nil, newQuarantineError(errRelayQuarantined)
	}
	now := time.Now().UTC()
	attachments, err := repository.ListRelayAuthorizedAttachments(ctx, relay.ID, now)
	if err != nil {
		return nil, err
	}
	rows, err := repository.ListTunnels(ctx)
	if err != nil {
		return nil, err
	}
	tunnels := make(map[uint]model.Tunnel, len(rows))
	for _, tun := range rows {
		tunnels[tun.ID] = tun
	}
	services := make([]protocol.RelayServiceSpec, 0, len(attachments))
	attachedTunnels := make(map[uint]struct{})

	for _, att := range attachments {
		tun, ok := tunnels[att.TunnelID]
		if !ok || !tun.Enabled || tun.IsQuarantined() {
			continue
		}
		spec := protocol.RelayServiceSpec{
			ServiceName:    att.ServiceName,
			ServiceType:    "http_ingress",
			TunnelID:       tun.ID,
			TunnelPublicID: tun.TunnelID,
			ConnectorID:    att.ConnectorID,
			Token:          att.SessionToken,
			Transport:      att.Transport,
			State:          att.State,
		}
		attachedTunnels[tun.ID] = struct{}{}
		services = append(services, spec)
	}

	services = append(services, collectRelayComputeServices(ctx, relay, computeSupported, now)...)
	// Include enabled L4 TCP/UDP services still served by this relay, keeping migrating services
	// active until same-IP Edge attachment is verified or different-IP relay_id is cleared.
	services = append(services, collectRelayL4Services(ctx, relay, tunnels, attachedTunnels, now)...)

	return &protocol.RelayRuntimeConfigResponse{
		ID:                  relay.ID,
		RelayID:             relay.RelayID,
		PoolID:              relay.PoolID,
		Name:                relay.Name,
		PublicAddr:          relay.PublicAddr,
		TransportPort:       relay.TransportPort,
		WSPort:              relay.WSPort,
		GatewayAddr:         relay.GatewayAddr,
		GatewayPort:         relay.GatewayPort,
		GatewayTLS:          relay.GatewayTLS,
		GatewaySecret:       relay.GatewaySecret,
		SupportedTransports: decodeJSONStringSlice(ctx, relay.SupportedTransportsJSON),
		NoisePrivateKey:     relay.NoisePrivateKey,
		NoisePublicKey:      relay.NoisePublicKey,
		Draining:            relay.Draining,
		LeaseTTLSeconds:     resolveTunnelLeaseTTLSeconds(ctx),
		UpdatedAtUnix:       relay.UpdatedAt.Unix(),
		Services:            services,
	}, nil
}

func collectRelayComputeServices(ctx context.Context, relay *model.TunnelRelay, computeSupported bool, now time.Time) []protocol.RelayServiceSpec {
	if !computeSupported || relay.Draining {
		return nil
	}
	attachments, err := repository.ListActiveComputeRelayAttachmentsForRelay(ctx, relay.ID, now)
	if err != nil {
		logger.ErrorF(ctx, "list compute relay attachments failed: relay_id=%s err=%v", relay.RelayID, err)
		return nil
	}
	return computeAttachmentServices(attachments)
}

func computeAttachmentServices(attachments []repository.VerifiedComputeRelayAttachment) []protocol.RelayServiceSpec {
	out := make([]protocol.RelayServiceSpec, 0, len(attachments))
	for _, att := range attachments {
		if att.SessionToken == "" || att.NodeToken == "" {
			continue
		}
		out = append(out, protocol.RelayServiceSpec{
			ServiceName:    att.ServiceName,
			ServiceType:    protocol.ComputeIngressService,
			ComputeNodeID:  att.ComputeNodeID,
			ConnectorID:    fmt.Sprintf("compute:%d", att.ComputeNodeID),
			Token:          att.SessionToken,
			Transport:      model.TunnelTransportNoise,
			State:          model.TunnelAttachmentStateActive,
			ComputeCallKey: protocol.DirectComputePublicKey(att.NodeToken),
		})
	}
	return out
}

func collectRelayL4Services(ctx context.Context, relay *model.TunnelRelay, tunnels map[uint]model.Tunnel, attachedTunnels map[uint]struct{}, now time.Time) []protocol.RelayServiceSpec {
	allL4, err := repository.ListTunnelServices(ctx, 0, 0)
	if err != nil {
		return nil
	}
	var verifiedEdges map[[2]uint]struct{}
	edgeByID := make(map[uint]*model.OpenFlareNode)
	var out []protocol.RelayServiceSpec
	for _, svc := range allL4 {
		if !svc.Enabled {
			continue
		}
		tun, ok := tunnels[svc.TunnelID]
		if !ok || !tun.Enabled || tun.IsQuarantined() {
			continue
		}
		if tun.RegionID != nil && svc.RelayID == 0 {
			continue
		}
		if !relayServesTunnelL4(svc.RelayID, relay.ID, svc.TunnelID, attachedTunnels) {
			continue
		}
		skip, nextVerified := relayShouldSkipMigratingL4(ctx, relay, &tun, &svc, verifiedEdges, edgeByID, now)
		verifiedEdges = nextVerified
		if skip {
			continue
		}
		out = append(out, l4ServiceSpec(&tun, &svc, tun.PreferredTransport))
	}
	return out
}

func relayShouldSkipMigratingL4(
	ctx context.Context,
	relay *model.TunnelRelay,
	tun *model.Tunnel,
	svc *model.TunnelService,
	verifiedEdges map[[2]uint]struct{},
	edgeByID map[uint]*model.OpenFlareNode,
	now time.Time,
) (bool, map[[2]uint]struct{}) {
	if tun.RegionID == nil || svc.EdgeNodeID == 0 {
		return false, verifiedEdges
	}
	if verifiedEdges == nil {
		loaded, err := loadActiveVerifiedEdgeAttachments(ctx, now)
		if err != nil {
			logger.ErrorF(ctx, "load verified edge attachments failed: relay_id=%s err=%v", relay.RelayID, err)
			loaded = map[[2]uint]struct{}{}
		}
		verifiedEdges = loaded
	}
	edge, loaded := edgeByID[svc.EdgeNodeID]
	if !loaded {
		edge, _ = repository.GetOpenFlareNodeByID(ctx, svc.EdgeNodeID)
		edgeByID[svc.EdgeNodeID] = edge
	}
	return !relayServesMigratingL4Service(relay, edge, tun.ID, verifiedEdges, now), verifiedEdges
}

func relayServesMigratingL4Service(relay *model.TunnelRelay, edge *model.OpenFlareNode, tunnelID uint, verifiedEdges map[[2]uint]struct{}, now time.Time) bool {
	if !sameRelayAndEdgeHost(relay, edge) {
		return true
	}
	_, verified := verifiedEdges[[2]uint{tunnelID, edge.ID}]
	return !isEdgeIngressReady(edge, now) || !verified
}

func l4ServiceSpec(tun *model.Tunnel, svc *model.TunnelService, transport string) protocol.RelayServiceSpec {
	return protocol.RelayServiceSpec{
		ServiceName: l4ServiceName(svc.ID, svc.TunnelID), ServiceType: svc.ServiceType,
		TunnelID: tun.ID, TunnelPublicID: tun.TunnelID, Token: deriveL4ServiceToken(tun, svc),
		Transport: transport, ListenPort: svc.ListenPort, State: model.TunnelAttachmentStateActive,
	}
}

func relayServesTunnelL4(svcRelayID, relayID, tunnelID uint, attachedTunnels map[uint]struct{}) bool {
	if svcRelayID == relayID {
		return true
	}
	if svcRelayID != 0 {
		return false
	}
	_, attached := attachedTunnels[tunnelID]
	return attached
}

func l4ServiceName(serviceID, tunnelID uint) string {
	return fmt.Sprintf("l4_t%d_s%d", tunnelID, serviceID)
}

func deriveL4ServiceToken(tun *model.Tunnel, svc *model.TunnelService) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", tun.AccessToken, tun.ID, svc.ID)))
	return "l4_" + hex.EncodeToString(sum[:16])
}
