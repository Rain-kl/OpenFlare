// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package node

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	ofws "github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

const (
	nodeStatusOnline         = "online"
	nodeStatusOffline        = "offline"
	nodeStatusPending        = "pending"
	nodeStatusQuarantined    = "quarantined"
	openrestyStatusHealthy   = "healthy"
	openrestyStatusUnhealthy = "unhealthy"
	openrestyStatusUnknown   = "unknown"
	githubReleasesAPIBase    = "https://api.github.com/repos/%s/releases"
	nodeTypeEdgeNode         = "edge_node"
	enginePingora            = "pingora"

	nodeTokenByteLength  = 16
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

func newRandomToken() (string, error) {
	buf := make([]byte, nodeTokenByteLength)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func tokenEqual(got, want string) bool {
	sumGot := sha256.Sum256([]byte(got))
	sumWant := sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(sumGot[:], sumWant[:]) == 1
}

func newServerNodeID() (string, error) {
	token, err := newRandomToken()
	if err != nil {
		return "", err
	}
	return "node-" + token, nil
}

func normalizeNodeType(value string) string {
	if value == model.OpenFlareComputeNodeType {
		return model.OpenFlareComputeNodeType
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

func normalizeOpenrestyStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case openrestyStatusHealthy:
		return openrestyStatusHealthy
	case openrestyStatusUnhealthy:
		return openrestyStatusUnhealthy
	default:
		return openrestyStatusUnknown
	}
}

func cloneCoordinate(value *float64) *float64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func resolveNodeIPManualOverride(input Input, existing *model.OpenFlareNode, normalizedIP string) bool {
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

func computeNodeStatus(node *model.OpenFlareNode) string {
	return computeNodeStatusAt(node, time.Now())
}

func computeNodeStatusAt(node *model.OpenFlareNode, now time.Time) string {
	if node == nil {
		return nodeStatusOffline
	}
	if node.IsQuarantined() {
		return nodeStatusQuarantined
	}
	if node.LastSeenAt == nil || node.LastSeenAt.IsZero() {
		return nodeStatusPending
	}
	// 默认离线阈值 60 秒（与 node_offline_threshold 默认一致），避免在这里读取配置
	// 实际阈值会在需要精确判断的地方通过 getNodeOfflineThreshold 读取
	threshold := 60 * time.Second
	if now.Sub(*node.LastSeenAt) > threshold {
		return nodeStatusOffline
	}
	return nodeStatusOnline
}

// StatusAt reports whether the node is registered, online, offline, or quarantined.
func StatusAt(node *model.OpenFlareNode, now time.Time) string {
	return computeNodeStatusAt(node, now)
}

func nodeViewLastSeenAt(node *model.OpenFlareNode) any {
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

func setOFCPeerListenPort(node *model.OpenFlareNode, port *uint16) error {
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
	computeMode model.ComputeConnectionMode
	relayPoolID uint
	directURL   string
	peerPort    uint16
	peerIP      string
	peerGroup   string
}

func nodeRoutingSettings(node *model.OpenFlareNode) routingSettings {
	settings := routingSettings{
		computeMode: node.ComputeConnectionMode,
		relayPoolID: node.ComputeRelayPoolID,
		directURL:   node.ComputeDirectURL,
	}
	if node.NodeType == nodeTypeEdgeNode {
		settings.peerPort = node.OFCPeerListenPort
		settings.peerIP = strings.TrimSpace(node.IP)
		settings.peerGroup = node.NetworkGroup
	}
	return settings
}

func buildNodeView(node *model.OpenFlareNode) *View {
	if node == nil {
		return nil
	}
	status := computeNodeStatus(node)
	view := &View{
		ID:                         node.ID,
		OwnerUserID:                node.OwnerUserID,
		NodeID:                     node.NodeID,
		Name:                       node.Name,
		IP:                         node.IP,
		TunnelIngressPort:          node.TunnelIngressPort,
		TunnelIngressLivePort:      node.TunnelIngressLivePort,
		IPManualOverride:           node.IPManualOverride,
		ASN:                        node.ASN,
		ASNOrg:                     strings.TrimSpace(node.ASNOrg),
		GeoName:                    strings.TrimSpace(node.GeoName),
		GeoLatitude:                node.GeoLatitude,
		GeoLongitude:               node.GeoLongitude,
		GeoManualOverride:          node.GeoManualOverride,
		GeoSource:                  strings.TrimSpace(node.GeoSource),
		NetworkGroup:               strings.TrimSpace(node.NetworkGroup),
		CapacityBandwidthMbps:      node.CapacityBandwidthMbps,
		CapacityConnections:        node.CapacityConnections,
		CapacityWeight:             normalizeNodeCapacityWeight(node.CapacityWeight),
		Tags:                       []model.NodeTagSummary{},
		AccessToken:                node.AccessToken,
		UpdateChannel:              strings.TrimSpace(node.UpdateChannel),
		UpdateTag:                  strings.TrimSpace(node.UpdateTag),
		RestartOpenrestyRequested:  node.RestartOpenrestyRequested,
		Version:                    node.Version,
		ExtVersion:                 node.ExtVersion,
		OpenrestyStatus:            normalizeOpenrestyStatus(node.OpenrestyStatus),
		OpenrestyMessage:           strings.TrimSpace(node.OpenrestyMessage),
		Status:                     status,
		CurrentVersion:             node.CurrentVersion,
		LastSeenAt:                 nodeViewLastSeenAt(node),
		LastHeartbeatAt:            node.LastSeenAt,
		LastError:                  node.LastError,
		CreatedAt:                  node.CreatedAt,
		UpdatedAt:                  node.UpdatedAt,
		AutoUpdateEnabled:          node.AutoUpdateEnabled,
		EdgeUpdateSupported:        node.HasCapability(model.EdgeUpdateCapability),
		UpdateRequested:            node.UpdateRequested,
		NodeType:                   node.NodeType,
		ComputeConnectionMode:      string(node.ComputeConnectionMode),
		ComputeRelayPoolID:         node.ComputeRelayPoolID,
		ComputeDirectURL:           node.ComputeDirectURL,
		ComputeAdvertisedDirectURL: node.ComputeAdvertisedDirectURL,
		ComputeInvokeSocket:        node.ComputeInvokeSocket,
		HostFingerprint:            node.HostFingerprint,
		QuarantinedAt:              node.QuarantinedAt,
		QuarantineReason:           strings.TrimSpace(node.QuarantineReason),
		IsQuarantined:              node.IsQuarantined(),
	}
	if capacity := node.CurrentComputeCapacity(time.Now()); capacity != nil {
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

func buildNodeAgentReleaseView(node *model.OpenFlareNode, release *githubReleaseResponse, channel releaseChannel) *AgentReleaseInfo {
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
	view.HasUpdate = isVersionNewer(currentVersion, release.TagName)
	if isPingoraNode(node) {
		view.HasUpdate = isNewerEdgeRelease(currentVersion, release.TagName)
	}
	return view
}

func isVersionNewer(current string, latest string) bool {
	return compareVersions(current, latest) < 0
}

func compareVersions(local, remote string) int {
	return util.CompareVersions(local, remote)
}

func fetchLatestGitHubRelease(ctx context.Context, repo string, channel releaseChannel) (*githubReleaseResponse, error) {
	switch normalizeReleaseChannel(string(channel)) {
	case releaseChannelPreview:
		return fetchLatestPreviewGitHubRelease(ctx, repo)
	case releaseChannelStable:
		return fetchLatestStableGitHubRelease(ctx, repo)
	default:
		return fetchLatestStableGitHubRelease(ctx, repo)
	}
}

func fetchLatestStableGitHubRelease(ctx context.Context, repo string) (*githubReleaseResponse, error) {
	url := fmt.Sprintf(githubReleasesAPIBase+"/latest", strings.TrimSpace(repo))
	req, err := newGitHubReleaseRequest(ctx, url)
	if err != nil {
		return nil, errors.New("failed to create update request")
	}
	resp, err := releaseHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get latest version: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub returned an unexpected status: %s", resp.Status)
	}
	release, err := decodeGitHubRelease(resp.Body)
	if err != nil || (!strings.HasPrefix(release.TagName, "edge-v") && !strings.HasPrefix(release.TagName, "tunnel-v")) {
		return release, err
	}
	return fetchGitHubReleaseFromList(ctx, repo, false)
}

func fetchLatestPreviewGitHubRelease(ctx context.Context, repo string) (*githubReleaseResponse, error) {
	release, err := fetchGitHubReleaseFromList(ctx, repo, true)
	if err != nil || release != nil {
		return release, err
	}
	return nil, errors.New("no preview release is currently available")
}

func fetchGitHubReleaseFromList(ctx context.Context, repo string, prerelease bool) (*githubReleaseResponse, error) {
	url := fmt.Sprintf(githubReleasesAPIBase+"?per_page=20", strings.TrimSpace(repo))
	req, err := newGitHubReleaseRequest(ctx, url)
	if err != nil {
		return nil, errors.New("failed to create update request")
	}
	resp, err := releaseHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get preview version: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub returned an unexpected status: %s", resp.Status)
	}
	var releases []githubReleaseResponse
	if err = json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return nil, errors.New("failed to parse preview version information")
	}
	for _, release := range releases {
		if release.Draft || release.Prerelease != prerelease || strings.HasPrefix(release.TagName, "edge-v") || strings.HasPrefix(release.TagName, "tunnel-v") {
			continue
		}
		releaseCopy := release
		return &releaseCopy, nil
	}
	return nil, nil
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
