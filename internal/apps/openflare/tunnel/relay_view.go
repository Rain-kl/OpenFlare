// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package tunnel

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	ofgeoip "github.com/Rain-kl/Wavelet/internal/apps/openflare/geoip"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/websocket"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/repository"
	pkggeoip "github.com/Rain-kl/Wavelet/pkg/geoip"
	"github.com/Rain-kl/Wavelet/pkg/geoip/iputil"
	"github.com/Rain-kl/Wavelet/pkg/logger"
)

// GetRelayBootstrapToken returns (initializing if empty) the global relay discovery bootstrap token.
func GetRelayBootstrapToken(ctx context.Context) (*RelayBootstrapView, error) {
	token, err := ensureRelayDiscoveryToken(ctx)
	if err != nil {
		return nil, err
	}
	return buildRelayBootstrapView(ctx, token), nil
}

// RotateRelayBootstrapToken rotates the global relay discovery bootstrap token.
func RotateRelayBootstrapToken(ctx context.Context) (*RelayBootstrapView, error) {
	token, err := GenerateRandomToken("rdisc_", tunnelSecretTokenBytes)
	if err != nil {
		return nil, err
	}
	if err := repository.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyRelayDiscoveryToken, token); err != nil {
		return nil, err
	}
	return buildRelayBootstrapView(ctx, token), nil
}

func ensureRelayDiscoveryToken(ctx context.Context) (string, error) {
	sc, err := repository.GetSystemConfigByKey(ctx, model.ConfigKeyRelayDiscoveryToken)
	if err == nil && strings.TrimSpace(sc.Value) != "" {
		return strings.TrimSpace(sc.Value), nil
	}
	token, err := GenerateRandomToken("rdisc_", tunnelSecretTokenBytes)
	if err != nil {
		return "", err
	}
	if err := repository.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyRelayDiscoveryToken, token); err != nil {
		return "", err
	}
	return token, nil
}

func buildRelayBootstrapView(ctx context.Context, discoveryToken string) *RelayBootstrapView {
	serverURL := resolveControlPlaneServerURL(ctx)
	wrapped, err := EncodeBootstrapToken(serverURL, bootstrapKindRelay, discoveryToken, "default")
	if err != nil {
		wrapped = discoveryToken
	}
	return &RelayBootstrapView{
		DiscoveryToken: discoveryToken,
		BootstrapToken: wrapped,
		ServerURL:      serverURL,
		DeployCommand:  fmt.Sprintf("openflare-relay --token %s", wrapped),
	}
}

func buildRelayDeployView(ctx context.Context, relay *model.TunnelRelay, view RelayView, poolKey string) *RelayDeployView {
	serverURL := resolveControlPlaneServerURL(ctx)
	wrapped, err := EncodeBootstrapToken(serverURL, bootstrapKindRelay, relay.AccessToken, poolKey)
	if err != nil {
		wrapped = relay.AccessToken
	}
	cmd := fmt.Sprintf("openflare-relay --token %s", wrapped)
	if serverURL == "" {
		cmd = fmt.Sprintf("openflare-relay --server-url <SERVER_URL> --token %s", relay.AccessToken)
	}
	return &RelayDeployView{
		Relay:          view,
		AccessToken:    relay.AccessToken,
		BootstrapToken: wrapped,
		ServerURL:      serverURL,
		DeployCommand:  cmd,
	}
}

func resolveControlPlaneServerURL(ctx context.Context) string {
	sc, err := repository.GetSystemConfigByKey(ctx, model.ConfigKeyServerAddress)
	if err != nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(sc.Value), "/")
}

func validateRelayPorts(transportPort, wsPort, gatewayPort int) (int, int, int, error) {
	if transportPort == 0 {
		transportPort = defaultRelayTransportPort
	}
	if transportPort < 1 || transportPort > 65535 {
		return 0, 0, 0, newValidationError(errRelayPortInvalid)
	}
	if wsPort < 0 || wsPort > 65535 {
		return 0, 0, 0, newValidationError(errRelayOptionalPortInvalid)
	}
	if gatewayPort == 0 {
		gatewayPort = defaultRelayGatewayPort
	}
	if gatewayPort < 1 || gatewayPort > 65535 {
		return 0, 0, 0, newValidationError(errRelayPortInvalid)
	}
	return transportPort, wsPort, gatewayPort, nil
}

func normalizeRelayTransports(input []string) ([]string, error) {
	if len(input) == 0 {
		return []string{model.TunnelTransportNoise, model.TunnelTransportTCP}, nil
	}
	seen := make(map[string]struct{}, len(input))
	out := make([]string, 0, len(input))
	for _, raw := range input {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		if !slices.Contains(validTunnelTransports, t) {
			return nil, newValidationError(errRelayTransportsInvalid)
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, newValidationError(errRelayTransportsInvalid)
	}
	return out, nil
}

func applyRelayGeo(ctx context.Context, relay *model.TunnelRelay, rawAddr string) {
	if relay == nil || relay.GeoManualOverride {
		return
	}
	ip := net.ParseIP(strings.TrimSpace(rawAddr))
	if ip == nil {
		lookupCtx, cancel := context.WithTimeout(ctx, relayDNSLookupTimeout)
		defer cancel()
		if addrs, err := net.DefaultResolver.LookupIPAddr(lookupCtx, strings.TrimSpace(rawAddr)); err == nil && len(addrs) > 0 {
			ip = addrs[0].IP
		}
	}
	if ip == nil || !iputil.IsPublic(ip) {
		return
	}
	info, err := ofgeoip.GeoInfoFromIP(ip)
	if err != nil {
		logger.WarnF(ctx, "resolve relay geoip failed: ip=%s err=%v", ip.String(), err)
		return
	}
	if info == nil {
		return
	}
	if name := strings.TrimSpace(info.Name); name != "" {
		relay.GeoName = name
	}
	if info.Latitude != nil && info.Longitude != nil {
		relay.GeoLatitude = cloneCoordinate(info.Latitude)
		relay.GeoLongitude = cloneCoordinate(info.Longitude)
		return
	}
	if lat, lon, ok := pkggeoip.CountryCentroidByISO(info.ISOCode); ok {
		relay.GeoLatitude = cloneFloat(lat)
		relay.GeoLongitude = cloneFloat(lon)
		return
	}
	if lat, lon, ok := pkggeoip.CountryCentroidByName(info.Name); ok {
		relay.GeoLatitude = cloneFloat(lat)
		relay.GeoLongitude = cloneFloat(lon)
	}
}

func cloneFloat(v float64) *float64 {
	c := v
	return &c
}

func cloneCoordinate(v *float64) *float64 {
	if v == nil {
		return nil
	}
	return cloneFloat(*v)
}

func loadPoolKeyMap(ctx context.Context) map[uint]string {
	pools, err := repository.ListTunnelRelayPools(ctx)
	if err != nil {
		return map[uint]string{}
	}
	out := make(map[uint]string, len(pools))
	for _, pool := range pools {
		out[pool.ID] = pool.PoolKey
	}
	return out
}

func resolveRelayOfflineWindow(ctx context.Context) time.Duration {
	ttlSeconds := resolveTunnelLeaseTTLSeconds(ctx)
	hbMs := resolveTunnelHeartbeatMS(ctx)
	window := max(time.Duration(ttlSeconds)*time.Second, time.Duration(hbMs*relayOfflineHeartbeatMultiplier)*time.Millisecond)
	if window < minRelayOfflineWindow {
		return minRelayOfflineWindow
	}
	return window
}

func buildRelayView(ctx context.Context, relay *model.TunnelRelay, poolKey string, now time.Time, offlineWindow time.Duration) RelayView {
	wsConnected := websocket.IsRelayConnected(relay.RelayID)
	effective := computeRelayEffectiveStatus(relay, wsConnected, now, offlineWindow)
	return RelayView{
		ID:                  relay.ID,
		RelayID:             relay.RelayID,
		PoolID:              relay.PoolID,
		PoolKey:             poolKey,
		Name:                relay.Name,
		PublicAddr:          relay.PublicAddr,
		IPManualOverride:    relay.IPManualOverride,
		TransportPort:       relay.TransportPort,
		WSPort:              relay.WSPort,
		GatewayAddr:         relay.GatewayAddr,
		GatewayPort:         relay.GatewayPort,
		GatewayTLS:          relay.GatewayTLS,
		ComputeGatewayURL:   relay.ComputeGatewayURL,
		SupportedTransports: decodeJSONStringSlice(ctx, relay.SupportedTransportsJSON),
		NoisePublicKey:      relay.NoisePublicKey,
		GeoName:             relay.GeoName,
		GeoLatitude:         cloneCoordinate(relay.GeoLatitude),
		GeoLongitude:        cloneCoordinate(relay.GeoLongitude),
		GeoManualOverride:   relay.GeoManualOverride,
		ZoneTag:             relay.ZoneTag,
		ColocatedEdgeNodeID: relay.ColocatedEdgeNodeID,
		Weight:              relay.Weight,
		MaxTunnels:          relay.MaxTunnels,
		Draining:            relay.Draining,
		Status:              relay.Status,
		EffectiveStatus:     effective,
		WSConnected:         wsConnected,
		RuntimeStatus:       relay.RuntimeStatus,
		ActiveConnectors:    relay.ActiveConnectors,
		ActiveStreams:       relay.ActiveStreams,
		CPUUsagePercent:     relay.CPUUsagePercent,
		MemoryUsagePercent:  relay.MemoryUsagePercent,
		Version:             relay.Version,
		EngineVersion:       relay.EngineVersion,
		ContractVersion:     relay.ContractVersion,
		Capabilities:        decodeJSONStringSlice(ctx, relay.CapabilitiesJSON),
		AutoUpdateEnabled:   relay.AutoUpdateEnabled,
		UpdateRequested:     relay.UpdateRequested,
		UpdateChannel:       relay.UpdateChannel,
		UpdateTag:           relay.UpdateTag,
		LastSeenAt:          relay.LastSeenAt,
		LastError:           relay.LastError,
		QuarantinedAt:       relay.QuarantinedAt,
		QuarantineReason:    relay.QuarantineReason,
		Metadata:            decodeJSONObject(ctx, relay.MetadataJSON),
		CreatedAt:           relay.CreatedAt,
		UpdatedAt:           relay.UpdatedAt,
	}
}

func computeRelayEffectiveStatus(relay *model.TunnelRelay, wsConnected bool, now time.Time, offlineWindow time.Duration) string {
	if relay.IsQuarantined() {
		return model.TunnelNodeStatusQuarantined
	}
	if relay.Draining {
		return model.TunnelNodeStatusDraining
	}
	if relay.LastSeenAt == nil || relay.LastSeenAt.IsZero() {
		if wsConnected {
			return model.TunnelNodeStatusOnline
		}
		return model.TunnelNodeStatusPending
	}
	if wsConnected || now.Sub(*relay.LastSeenAt) <= offlineWindow {
		return model.TunnelNodeStatusOnline
	}
	return model.TunnelNodeStatusOffline
}
