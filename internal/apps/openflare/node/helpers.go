// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	ofws "github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const (
	nodeStatusOnline      = "online"
	nodeStatusOffline     = "offline"
	nodeStatusPending     = "pending"
	nodeStatusQuarantined = "quarantined"
	edgeStatusHealthy     = "healthy"
	edgeStatusUnhealthy   = "unhealthy"
	edgeStatusUnknown     = "unknown"
	githubReleasesAPIBase = "https://api.github.com/repos/%s/releases"
	nodeTypeEdgeNode      = "edge_node"
	enginePingora         = "pingora"

	maxNodeIPLength      = 64
	maxNodeGeoNameLength = 128
)

type releaseChannel string

const (
	releaseChannelStable  releaseChannel = "stable"
	releaseChannelPreview releaseChannel = "preview"
)

var releaseHTTPClient = &http.Client{Timeout: 30 * time.Second}

type githubReleaseResponse struct {
	TagName     string `json:"tag_name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	Prerelease  bool   `json:"prerelease"`
	Draft       bool   `json:"draft"`
	Assets      []struct {
		Name string `json:"name"`
	} `json:"assets"`
}

func tokenEqual(got, want string) bool {
	sumGot := sha256.Sum256([]byte(got))
	sumWant := sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(sumGot[:], sumWant[:]) == 1
}

func normalizeNodeType(value string) string {
	if value == cpnode.OpenFlareComputeNodeType {
		return cpnode.OpenFlareComputeNodeType
	}
	return nodeTypeEdgeNode
}

func normalizeReleaseChannel(channel string) releaseChannel {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case string(releaseChannelPreview):
		return releaseChannelPreview
	default:
		return releaseChannelStable
	}
}

func (channel releaseChannel) String() string {
	if channel == releaseChannelPreview {
		return string(releaseChannelPreview)
	}
	return string(releaseChannelStable)
}

func normalizeEdgeStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case edgeStatusHealthy:
		return edgeStatusHealthy
	case edgeStatusUnhealthy:
		return edgeStatusUnhealthy
	default:
		return edgeStatusUnknown
	}
}

func cloneCoordinate(value *float64) *float64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func resolveNodeIPManualOverride(input Input, existing *cpnode.OpenFlareNode, normalizedIP string) bool {
	if input.IPManualOverride != nil {
		return *input.IPManualOverride
	}
	if existing == nil {
		return strings.TrimSpace(normalizedIP) != ""
	}
	if existing.IPManualOverride {
		return true
	}
	return strings.TrimSpace(normalizedIP) != "" && strings.TrimSpace(normalizedIP) != strings.TrimSpace(existing.IP)
}

func setNodeAddresses(n *cpnode.OpenFlareNode, input Input, ip string, reported cpnode.Addresses) error {
	legacy := input.IPv4Override == nil && input.IPv6Override == nil
	edge := n.NodeType == nodeTypeEdgeNode || n.NodeType == ""
	// An old client can clear just the primary lock without sending its IP.
	if legacy && edge && n.IPManualOverride && input.IPManualOverride != nil && !*input.IPManualOverride && (ip == "" || ip == n.IP) {
		if strings.Contains(n.IP, ":") {
			input.IPv6Override = new(string)
		} else {
			input.IPv4Override = new(string)
		}
	} else if legacy {
		if n.ID != 0 && ip == "" && input.IPManualOverride == nil {
			return nil
		}
		locked := resolveNodeIPManualOverride(input, n, ip)
		if n.ID == 0 {
			locked = resolveNodeIPManualOverride(input, nil, ip)
		}
		n.IP, n.IPManualOverride = ip, locked
		if !edge {
			return nil
		}
		target := &n.IPv4Override
		if strings.Contains(ip, ":") {
			target = &n.IPv6Override
		}
		*target = ""
		if locked {
			*target = ip
		}
		return nil
	}
	for _, item := range []struct {
		value, dest *string
		v6          bool
	}{
		{input.IPv4Override, &n.IPv4Override, false}, {input.IPv6Override, &n.IPv6Override, true},
	} {
		if item.value == nil {
			continue
		}
		raw := strings.TrimSpace(*item.value)
		if raw != "" {
			addr, err := netip.ParseAddr(raw)
			if err != nil || addr.Is6() != item.v6 || addr.Is4In6() || addr.Zone() != "" || !addr.IsGlobalUnicast() {
				return newValidationError(errNodeIPInvalid)
			}
			raw = addr.String()
		}
		*item.dest = raw
	}
	v4, v6 := n.IPv4Override, n.IPv6Override
	if v4 == "" {
		v4 = reported.IPv4
	}
	if v6 == "" {
		v6 = reported.IPv6
	}
	if !n.HasCapability(cpnode.ListenerReport) && !n.IPManualOverride && n.IP != "" && n.IP != "0.0.0.0" {
		if strings.Contains(n.IP, ":") && v6 == "" {
			v6 = n.IP
		}
		if !strings.Contains(n.IP, ":") && v4 == "" {
			v4 = n.IP
		}
	}
	if v6 != "" && (v4 == "" || strings.Contains(n.IP, ":")) {
		n.IP, n.IPManualOverride = v6, n.IPv6Override != ""
	} else {
		n.IP, n.IPManualOverride = v4, n.IPv4Override != ""
	}
	return nil
}

func normalizeNodeInput(input Input) (string, string, string, *float64, *float64, bool, error) {
	name := strings.TrimSpace(input.Name)
	ip := strings.TrimSpace(input.IP)
	geoName := strings.TrimSpace(input.GeoName)
	if err := validateNodeIPInput(input, ip); err != nil {
		return "", "", "", nil, nil, false, err
	}
	if len(geoName) > maxNodeGeoNameLength {
		return "", "", "", nil, nil, false, newValidationError(errNodeGeoNameTooLong)
	}

	geoLatitude := cloneCoordinate(input.GeoLatitude)
	geoLongitude := cloneCoordinate(input.GeoLongitude)
	if err := validateNodeGeoCoordinates(geoLatitude, geoLongitude); err != nil {
		return "", "", "", nil, nil, false, err
	}

	manualOverride := input.GeoManualOverride || geoName != "" || geoLatitude != nil || geoLongitude != nil
	if !manualOverride || (geoLatitude == nil && geoLongitude == nil && geoName == "") {
		return name, ip, "", nil, nil, false, nil
	}
	return name, ip, geoName, geoLatitude, geoLongitude, true, nil
}

func validateNodeIPInput(input Input, ip string) error {
	if len(ip) > maxNodeIPLength {
		return newValidationError(errNodeIPTooLong)
	}
	if ip != "" && net.ParseIP(ip) == nil {
		return newValidationError(errNodeIPInvalid)
	}
	if input.IPManualOverride != nil && *input.IPManualOverride && ip == "" {
		return newValidationError(errNodeIPManualRequired)
	}
	return nil
}

func validateNodeGeoCoordinates(geoLatitude, geoLongitude *float64) error {
	if (geoLatitude == nil) != (geoLongitude == nil) {
		return newValidationError(errNodeGeoCoordinateMismatch)
	}
	if geoLatitude != nil && (*geoLatitude < -90 || *geoLatitude > 90) {
		return newValidationError(errNodeGeoLatitudeInvalid)
	}
	if geoLongitude != nil && (*geoLongitude < -180 || *geoLongitude > 180) {
		return newValidationError(errNodeGeoLongitudeInvalid)
	}
	return nil
}

func computeNodeStatus(node *cpnode.OpenFlareNode) string {
	return computeNodeStatusAt(node, time.Now())
}

func computeNodeStatusAt(node *cpnode.OpenFlareNode, now time.Time) string {
	if node == nil {
		return nodeStatusOffline
	}
	if node.IsQuarantined() {
		return nodeStatusQuarantined
	}
	if node.LastSeenAt == nil || node.LastSeenAt.IsZero() {
		return nodeStatusPending
	}
	if now.Sub(*node.LastSeenAt) > cpnode.OpenFlareNodeHeartbeatTimeout {
		return nodeStatusOffline
	}
	return nodeStatusOnline
}

// StatusAt reports whether the node is registered, online, offline, or quarantined.
func StatusAt(node *cpnode.OpenFlareNode, now time.Time) string {
	return computeNodeStatusAt(node, now)
}

func nodeViewLastSeenAt(node *cpnode.OpenFlareNode) any {
	if node == nil {
		return time.Time{}
	}
	if ofws.IsAgentConnected(node.NodeID) {
		return ofws.AgentWSConnectedLastSeenValue
	}
	if node.LastSeenAt == nil {
		return time.Time{}
	}
	return *node.LastSeenAt
}

func setOFCPeerListenPort(node *cpnode.OpenFlareNode, port *uint16) error {
	if port == nil {
		return nil
	}
	if node.NodeType != nodeTypeEdgeNode || *port == 0 {
		return newValidationError(errOFCPeerListenPort)
	}
	node.OFCPeerListenPort = *port
	return nil
}

type routingSettings struct {
	peerPort uint16
	peerIP   string
}

func nodeRoutingSettings(node *cpnode.OpenFlareNode) routingSettings {
	var settings routingSettings
	if node.NodeType == nodeTypeEdgeNode {
		settings.peerPort = node.OFCPeerListenPort
		settings.peerIP = strings.TrimSpace(node.IP)
	}
	return settings
}

func buildNodeView(node *cpnode.OpenFlareNode) *View {
	if node == nil {
		return nil
	}
	status := computeNodeStatus(node)
	view := &View{
		ID:                    node.ID,
		OwnerUserID:           node.OwnerUserID,
		NodeID:                node.NodeID,
		Name:                  node.Name,
		IP:                    node.IP,
		TunnelIngressPort:     node.TunnelIngressPort,
		TunnelIngressLivePort: node.TunnelIngressLivePort,
		IPManualOverride:      node.IPManualOverride,
		IPv4Probed:            node.HasCapability(cpnode.IPv4Probed),
		IPv4Override:          node.IPv4Override, IPv6Override: node.IPv6Override,
		ASN:                   node.ASN,
		ASNOrg:                strings.TrimSpace(node.ASNOrg),
		GeoName:               strings.TrimSpace(node.GeoName),
		GeoLatitude:           node.GeoLatitude,
		GeoLongitude:          node.GeoLongitude,
		GeoManualOverride:     node.GeoManualOverride,
		GeoSource:             strings.TrimSpace(node.GeoSource),
		CapacityBandwidthMbps: node.CapacityBandwidthMbps,
		CapacityConnections:   node.CapacityConnections,
		CapacityWeight:        normalizeNodeCapacityWeight(node.CapacityWeight),
		Tags:                  []cpnode.TagSummary{},
		AccessToken:           node.AccessToken,
		UpdateChannel:         strings.TrimSpace(node.UpdateChannel),
		UpdateTag:             strings.TrimSpace(node.UpdateTag),
		RestartEdgeRequested:  node.RestartEdgeRequested,
		Version:               node.Version,
		ExtVersion:            node.ExtVersion,
		EdgeStatus:            normalizeEdgeStatus(node.EdgeStatus),
		EdgeMessage:           strings.TrimSpace(node.EdgeMessage),
		Status:                status,
		CurrentVersion:        node.CurrentVersion,
		LastSeenAt:            nodeViewLastSeenAt(node),
		LastHeartbeatAt:       node.LastSeenAt,
		LastError:             node.LastError,
		CreatedAt:             node.CreatedAt,
		UpdatedAt:             node.UpdatedAt,
		AutoUpdateEnabled:     node.AutoUpdateEnabled,
		EdgeUpdateSupported:   node.HasCapability(cpnode.EdgeUpdateCapability),
		UpdateRequested:       node.UpdateRequested,
		NodeType:              node.NodeType,
		ComputeInvokeSocket:   node.ComputeInvokeSocket,
		ComputeTargetExecutor: cpnode.IsComputeTargetExecutor(node.Engine, node.NodeType, node.IsQuarantined(), node.HasCapability(protocol.ComputeExecutorCapability)),
		HostFingerprint:       node.HostFingerprint,
		QuarantinedAt:         node.QuarantinedAt,
		QuarantineReason:      strings.TrimSpace(node.QuarantineReason),
		IsQuarantined:         node.IsQuarantined(),
	}
	if capacity := cpnode.CurrentComputeCapacity(node, time.Now()); capacity != nil {
		view.ComputeCapacity = capacity
		view.ComputeCapacityAt = node.ComputeCapacityAt
	}
	if view.IsQuarantined {
		view.AccessToken = ""
	}
	if view.UpdateChannel == "" {
		view.UpdateChannel = releaseChannelStable.String()
	}
	if view.NodeType == "" {
		view.NodeType = nodeTypeEdgeNode
	}
	if node.NodeType == nodeTypeEdgeNode {
		view.OFCPeerListenPort = node.OFCPeerListenPort
	}
	return view
}

func buildNodeAgentReleaseView(node *cpnode.OpenFlareNode, release *githubReleaseResponse, channel releaseChannel) *AgentReleaseInfo {
	currentVersion := strings.TrimSpace(node.Version)
	view := &AgentReleaseInfo{
		CurrentVersion:   currentVersion,
		Channel:          channel.String(),
		UpdateRequested:  node.UpdateRequested,
		RequestedChannel: normalizeReleaseChannel(node.UpdateChannel).String(),
		RequestedTag:     strings.TrimSpace(node.UpdateTag),
	}
	if release == nil {
		return view
	}
	view.TagName = release.TagName
	view.Body = release.Body
	view.HTMLURL = release.HTMLURL
	view.PublishedAt = release.PublishedAt
	view.Prerelease = release.Prerelease
	view.HasUpdate = isNewerEdgeRelease(currentVersion, release.TagName)
	return view
}

func fetchGitHubReleaseByTag(ctx context.Context, repo string, tag string) (*githubReleaseResponse, error) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return nil, errors.New("missing release version identifier")
	}
	url := fmt.Sprintf(githubReleasesAPIBase+"/tags/%s", strings.TrimSpace(repo), url.PathEscape(tag))
	req, err := newGitHubReleaseRequest(ctx, url)
	if err != nil {
		return nil, errors.New("failed to create update request")
	}
	resp, err := releaseHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get specified version: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("specified version was not found: %s", tag)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub returned an unexpected status: %s", resp.Status)
	}
	return decodeGitHubRelease(resp.Body)
}

func newGitHubReleaseRequest(ctx context.Context, url string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "OpenFlare-Server")
	return req, nil
}

func decodeGitHubRelease(reader io.Reader) (*githubReleaseResponse, error) {
	var release githubReleaseResponse
	if err := json.NewDecoder(reader).Decode(&release); err != nil {
		return nil, errors.New("failed to parse version information")
	}
	return &release, nil
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "unique")
}
