// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

// Package node owns node identity, eligibility, region bindings, and capability read models.
package node

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const (
	// EdgeNodeType identifies an OpenFlare Edge node.
	EdgeNodeType = store.OpenFlareEdgeNodeType
	// ComputeNodeType identifies a standalone OpenFlare Compute executor node.
	ComputeNodeType = store.OpenFlareComputeNodeType
	// OpenFlareEdgeNodeType aliases EdgeNodeType for legacy callers.
	OpenFlareEdgeNodeType = store.OpenFlareEdgeNodeType
	// OpenFlareComputeNodeType aliases ComputeNodeType for legacy callers.
	OpenFlareComputeNodeType = store.OpenFlareComputeNodeType
	// OpenFlareNodeHeartbeatTimeout is the maximum heartbeat age of an online node.
	OpenFlareNodeHeartbeatTimeout = store.OpenFlareNodeHeartbeatTimeout
	// EdgeUpdateCapability identifies nodes that support managed binary updates.
	EdgeUpdateCapability = store.EdgeUpdateCapability
	// DefaultOFCPeerPort is the UDP listening port assigned to new Edge nodes.
	DefaultOFCPeerPort = store.DefaultOFCPeerPort
	// DefaultTunnelIngressPort is the TCP listener for inbound OpenFlare Tunnel connections.
	DefaultTunnelIngressPort = store.DefaultTunnelIngressPort
	// NodeTagOrdinary distinguishes ordinary routing tags from selectable subregions.
	NodeTagOrdinary = store.NodeTagOrdinary
	// NodeTagRegion identifies node tags that represent compute/tunnel execution regions.
	NodeTagRegion = store.NodeTagRegion
	// EnginePingora identifies the Pingora-based Edge/Compute runtime.
	EnginePingora = "pingora"
	// OnlineNodeWindow bounds heartbeat freshness for live routing and onboarding.
	OnlineNodeWindow = 60 * time.Second
)

// OpenFlareNode stores an edge, relay, or tunnel client node.
type OpenFlareNode = store.OpenFlareNode // @name model.OpenFlareNode

// OFCScope selects one owner's graph namespace.
type OFCScope = store.OFCScope

// OpenFlareNodeListQuery describes a bounded node query.
type OpenFlareNodeListQuery = store.OpenFlareNodeListQuery

// OpenFlareNodeTag defines a routing tag or a selectable subregion.
type OpenFlareNodeTag = store.OpenFlareNodeTag

// OpenFlareNodeTagBinding assigns a tag to a node with an optional node-specific weight override.
type OpenFlareNodeTagBinding = store.OpenFlareNodeTagBinding

// TagSummary represents a node's effective tag attachment and resolved weight.
type TagSummary = store.TagSummary // @name model.NodeTagSummary

// StatusRef builds a lifecycle event reference from a node without exposing persistence types to listener.
func StatusRef(n *OpenFlareNode) listener.NodeStatusRef {
	if n == nil {
		return listener.NodeStatusRef{}
	}
	return listener.NodeStatusRef{
		NodeID:      n.NodeID,
		Name:        n.Name,
		NodeType:    n.NodeType,
		Quarantined: n.IsQuarantined(),
	}
}

// ErrRegionNotFound indicates the requested owner region tag does not exist.
var ErrRegionNotFound = store.ErrRegionNotFound

// EdgeRoutingContext captures the Edge attributes needed to compile Compute invocation paths.
type EdgeRoutingContext struct {
	ID                    uint
	NodeID                string
	OwnerUserID           uint64
	HostFingerprint       string
	OFCPeerPort           uint16
	HasComputeEdgeIngress bool
	HasEdgeMeshCompute    bool
}

// ExecutorCandidate describes an eligible Compute executor node and its effective region.
type ExecutorCandidate struct {
	ID               uint
	NodeID           string
	OwnerUserID      uint64
	NodeType         string
	Engine           string
	RegionID         uint
	HostFingerprint  string
	InvokeSocket     string
	CapabilitiesJSON string
	CapacityJSON     string
	CapacityAt       *time.Time
	LastSeenAt       *time.Time
	OFCPeerPort      uint16
}

// DirectComputeAuth holds derived per-node Ed25519 call signing material without exposing raw tokens.
type DirectComputeAuth struct {
	SigningKey    ed25519.PrivateKey
	MeshPublicKey string
}

// MeshEdgeCandidate describes a colocated Edge node capable of forwarding OFC Compute traffic.
type MeshEdgeCandidate struct {
	NodeID             string
	HostFingerprint    string
	HasEdgeMeshCompute bool
}

// ProbeEndpoint describes an online Compute executor reachable for connectivity probing.
type ProbeEndpoint struct {
	ID              uint
	OwnerUserID     uint64
	HostFingerprint string
	InvokeSocket    string
	SigningKey      ed25519.PrivateKey
}

// BasicMeta projects non-secret node identity and status fields for cross-domain consumers.
type BasicMeta struct {
	ID                    uint
	NodeID                string
	Name                  string
	OwnerUserID           uint64
	NodeType              string
	Engine                string
	IP                    string
	HostFingerprint       string
	Quarantined           bool
	LastSeenAt            *time.Time
	TunnelIngressPort     uint16
	TunnelIngressLivePort uint16
	HasComputeEdgeIngress bool
}

// HasCapability reports whether capabilitiesJSON lists capability.
func HasCapability(capabilitiesJSON, capability string) bool {
	var capabilities []string
	return json.Unmarshal([]byte(capabilitiesJSON), &capabilities) == nil && slices.Contains(capabilities, capability)
}

// IsComputeTargetExecutor reports whether a node can execute Compute workloads.
func IsComputeTargetExecutor(engine, nodeType string, quarantined, hasExecutorCap bool) bool {
	return engine == EnginePingora && !quarantined &&
		(nodeType == ComputeNodeType || (nodeType == EdgeNodeType && hasExecutorCap))
}

// GetExecutorRegion resolves the node's single effective execution region ID (0 for main region).
func GetExecutorRegion(ctx context.Context, nodeID uint) (uint, error) {
	return store.GetExecutorRegion(ctx, nodeID)
}

// VerifyActiveExecutorRegion checks active executor ownership, token, and non-quarantine and returns its region.
func VerifyActiveExecutorRegion(ctx context.Context, nodeID uint, ownerID uint64, accessToken string) (uint, bool, error) {
	return store.VerifyActiveExecutorRegion(ctx, nodeID, ownerID, accessToken)
}

// ValidateTargetExecutors verifies that all ids belong to ownerID, match regionID, and can execute Compute workloads.
func ValidateTargetExecutors(ctx context.Context, ownerID uint64, regionID uint, ids []uint) (bool, error) {
	if len(ids) == 0 {
		return true, nil
	}
	rows, err := store.ListTargetExecutorRows(ctx, ownerID, regionID, ids)
	if err != nil {
		return false, err
	}
	if len(rows) != len(ids) {
		return false, nil
	}
	for _, row := range rows {
		quarantined := row.QuarantinedAt != nil && !row.QuarantinedAt.IsZero()
		if !IsComputeTargetExecutor(row.Engine, row.NodeType, quarantined, HasCapability(row.CapabilitiesJSON, protocol.ComputeExecutorCapability)) {
			return false, nil
		}
	}
	return true, nil
}

// LockRegionForReference acquires a shared lock on ownerID's regionID tag inside the active transaction.
func LockRegionForReference(ctx context.Context, ownerID uint64, regionID uint) error {
	return store.LockRegionForReference(ctx, ownerID, regionID)
}

// ListEligibleComputeExecutors filters the requested Pingora Edge/Compute nodes by owner and isolation.
func ListEligibleComputeExecutors(ctx context.Context, ownerID uint64, nodeIDs []uint) ([]ExecutorCandidate, error) {
	rows, err := store.ListEligibleComputeExecutors(ctx, ownerID, nodeIDs)
	if err != nil {
		return nil, err
	}
	out := make([]ExecutorCandidate, 0, len(rows))
	for _, row := range rows {
		out = append(out, ExecutorCandidate{
			ID:               row.ID,
			NodeID:           row.NodeID,
			OwnerUserID:      row.OwnerUserID,
			NodeType:         row.NodeType,
			Engine:           row.Engine,
			RegionID:         row.RegionID,
			HostFingerprint:  row.HostFingerprint,
			InvokeSocket:     row.InvokeSocket,
			CapabilitiesJSON: row.CapabilitiesJSON,
			CapacityJSON:     row.CapacityJSON,
			CapacityAt:       row.CapacityAt,
			LastSeenAt:       row.LastSeenAt,
			OFCPeerPort:      row.OFCPeerPort,
		})
	}
	return out, nil
}

// BatchDirectComputeAuth derives per-node Ed25519 call signing keys without exposing raw node tokens.
func BatchDirectComputeAuth(ctx context.Context, nodeIDs []uint) (map[uint]DirectComputeAuth, error) {
	tokens, err := store.BatchNodeTokens(ctx, nodeIDs)
	if err != nil {
		return nil, err
	}
	auth := make(map[uint]DirectComputeAuth, len(tokens))
	for id, token := range tokens {
		trimmed := strings.TrimSpace(token)
		if trimmed == "" {
			continue
		}
		auth[id] = DirectComputeAuth{
			SigningKey:    protocol.DirectComputeSigningKey(token),
			MeshPublicKey: protocol.DirectComputePublicKey(token),
		}
	}
	return auth, nil
}

// DirectComputeSigningKeyForToken derives a direct-invocation Ed25519 signing key from a node token.
func DirectComputeSigningKeyForToken(token string) ed25519.PrivateKey {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	return protocol.DirectComputeSigningKey(token)
}

// ListComputeMeshEdges returns live Edge mesh peers on the specified host fingerprints.
func ListComputeMeshEdges(ctx context.Context, ownerID uint64, hosts []string, since time.Time) ([]MeshEdgeCandidate, error) {
	rows, err := store.ListComputeMeshEdges(ctx, ownerID, hosts, since)
	if err != nil {
		return nil, err
	}
	out := make([]MeshEdgeCandidate, 0, len(rows))
	for _, row := range rows {
		out = append(out, MeshEdgeCandidate{
			NodeID:             row.NodeID,
			HostFingerprint:    row.HostFingerprint,
			HasEdgeMeshCompute: HasCapability(row.CapabilitiesJSON, protocol.EdgeMeshComputeCapability),
		})
	}
	return out, nil
}

// ListOnlineComputeNodesForProbes returns online same-host Compute executors for connectivity probing.
func ListOnlineComputeNodesForProbes(ctx context.Context, ownerID uint64, excludeNodeID uint, hostFingerprint string, since time.Time) ([]ProbeEndpoint, error) {
	targetHost := strings.TrimSpace(hostFingerprint)
	if targetHost == "" {
		return nil, nil
	}
	rows, err := store.ListOnlineComputeNodesForProbes(ctx, ownerID, excludeNodeID, since)
	if err != nil {
		return nil, err
	}
	out := make([]ProbeEndpoint, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.HostFingerprint) != targetHost {
			continue
		}
		out = append(out, ProbeEndpoint{
			ID:              row.ID,
			OwnerUserID:     row.OwnerUserID,
			HostFingerprint: row.HostFingerprint,
			InvokeSocket:    row.InvokeSocket,
			SigningKey:      DirectComputeSigningKeyForToken(row.AccessToken),
		})
	}
	return out, nil
}

// ListComputeEdgeIngressCandidates lists same-owner Edge listeners accepting Compute attachments.
func ListComputeEdgeIngressCandidates(ctx context.Context, ownerID uint64, now time.Time) ([]protocol.TunnelRelayCandidate, error) {
	now = now.UTC()
	rows, err := store.ListListeningEdges(db.WithPrimaryReads(ctx), ownerID, now.Add(-OnlineNodeWindow), true)
	if err != nil {
		return nil, err
	}
	candidates := make([]protocol.TunnelRelayCandidate, 0, len(rows))
	for _, row := range rows {
		if !usableIngressAddress(row.ID, row.IP) || !HasCapability(row.CapabilitiesJSON, protocol.ComputeEdgeIngressCapability) {
			continue
		}
		_, pubKey, err := protocol.DeriveEdgeTunnelNoiseKeypair(row.AccessToken)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, protocol.TunnelRelayCandidate{
			ID:                  protocol.EdgeAttachmentTargetBase + row.ID,
			RelayID:             row.NodeID,
			Name:                row.Name,
			PublicAddr:          row.IP,
			TransportPort:       int(row.TunnelIngressPort),
			SupportedTransports: []string{"noise"},
			NoisePublicKey:      pubKey,
			Weight:              100,
		})
	}
	return candidates, nil
}

func usableIngressAddress(id uint, rawIP string) bool {
	ip, err := netip.ParseAddr(rawIP)
	return err == nil && !ip.IsUnspecified() && !ip.IsMulticast() && id < protocol.EdgeAttachmentTargetBase
}

// ListBasicMetaByIDs returns public node metadata indexed by numeric node ID.
func ListBasicMetaByIDs(ctx context.Context, nodeIDs []uint) (map[uint]BasicMeta, error) {
	rows, err := store.ListBasicMetaByIDs(ctx, nodeIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[uint]BasicMeta, len(rows))
	for _, row := range rows {
		out[row.ID] = BasicMeta{
			ID:                    row.ID,
			NodeID:                row.NodeID,
			Name:                  row.Name,
			OwnerUserID:           row.OwnerUserID,
			NodeType:              row.NodeType,
			Engine:                row.Engine,
			IP:                    row.IP,
			HostFingerprint:       row.HostFingerprint,
			Quarantined:           row.QuarantinedAt != nil && !row.QuarantinedAt.IsZero(),
			LastSeenAt:            row.LastSeenAt,
			TunnelIngressPort:     row.TunnelIngressPort,
			TunnelIngressLivePort: row.TunnelIngressLivePort,
			HasComputeEdgeIngress: HasCapability(row.CapabilitiesJSON, protocol.ComputeEdgeIngressCapability),
		}
	}
	return out, nil
}

// RecordApplySummary updates compatibility columns in the caller's transaction.
// The returned notification must run after the caller commits.
func RecordApplySummary(ctx context.Context, nodeID, result, version, message string, now time.Time) (func(), error) {
	previous, err := store.UpdateApplySummary(ctx, nodeID, result, version, message, now)
	if err != nil {
		return nil, err
	}
	return func() {
		listener.EmitNodeConnectionChanged(db.WithoutTx(ctx), StatusRef(&previous), previous.Status, "online", now)
	}, nil
}

// ListNodes returns all registered nodes ordered newest first.
func ListNodes(ctx context.Context) ([]OpenFlareNode, error) {
	return store.ListNodes(ctx)
}

// ListNodesByNodeIDs returns nodes matching any of nodeIDs.
func ListNodesByNodeIDs(ctx context.Context, nodeIDs []string) ([]OpenFlareNode, error) {
	return store.ListNodesByNodeIDs(ctx, nodeIDs)
}

// GetNodeByID loads a node by numeric primary key.
func GetNodeByID(ctx context.Context, id uint) (*OpenFlareNode, error) {
	return store.GetNodeByID(ctx, id)
}

// GetNodeByNodeID loads a node by its string identifier.
func GetNodeByNodeID(ctx context.Context, nodeID string) (*OpenFlareNode, error) {
	return store.GetNodeByNodeID(ctx, nodeID)
}

// GetNodeByAccessToken loads a node by its agent access token.
func GetNodeByAccessToken(ctx context.Context, token string) (*OpenFlareNode, error) {
	return store.GetNodeByAccessToken(ctx, token)
}

// ListOwnerEdgeNodes returns non-quarantined Pingora Edge nodes owned by ownerID.
func ListOwnerEdgeNodes(ctx context.Context, ownerID uint64) ([]OpenFlareNode, error) {
	return store.ListOwnerEdgeNodes(ctx, ownerID)
}

// SingleOwner returns the single active non-system administrator user ID when unambiguous.
func SingleOwner(ctx context.Context) (uint64, error) {
	return store.SingleOwner(ctx)
}

// ListNodePage returns a paginated filtered node slice and total match count.
func ListNodePage(ctx context.Context, query OpenFlareNodeListQuery) ([]OpenFlareNode, int64, error) {
	return store.ListNodePage(ctx, query)
}

// CreateNode inserts a new node record.
func CreateNode(ctx context.Context, node *OpenFlareNode) error {
	return store.CreateNode(ctx, node)
}

// CreateNodeWithTags persists a node, its tag bindings, and optional default tunnel ingress atomically.
func CreateNodeWithTags(ctx context.Context, node *OpenFlareNode, specs []TagBindingSpec, ingressAvailable IngressCheck) error {
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if err := store.CreateNode(txCtx, node); err != nil {
			return err
		}
		if specs != nil {
			if err := store.ReplaceTagBindings(txCtx, node, toStoreTagSpecs(specs)); err != nil {
				return err
			}
		}
		if node.NodeType != OpenFlareEdgeNodeType || node.Engine != EnginePingora || node.TunnelIngressPort != 0 {
			return nil
		}
		if ingressAvailable == nil {
			return nil
		}
		available, err := ingressAvailable(txCtx, node.OwnerUserID, node.NodeID, node.ID, DefaultTunnelIngressPort)
		if err != nil || !available {
			return err
		}
		node.TunnelIngressPort = DefaultTunnelIngressPort
		return store.SetDefaultTunnelIngress(txCtx, node.ID)
	})
}

// SaveNode persists changes to an existing node.
func SaveNode(ctx context.Context, node *OpenFlareNode) error {
	return store.SaveNode(ctx, node)
}

// UpdateNodeFields updates selected columns on a node.
func UpdateNodeFields(ctx context.Context, node *OpenFlareNode, fields ...string) error {
	return store.UpdateNodeFields(ctx, node, fields...)
}

// UpdateNodeWithTags updates selected node fields and replaces tag bindings atomically.
func UpdateNodeWithTags(ctx context.Context, node *OpenFlareNode, specs []TagBindingSpec, fields ...string) error {
	if specs == nil {
		return store.UpdateNodeFields(ctx, node, fields...)
	}
	return db.WithinTx(ctx, func(txCtx context.Context) error {
		if err := store.UpdateNodeFieldsStrict(txCtx, node, fields...); err != nil {
			return err
		}
		return store.ReplaceTagBindings(txCtx, node, toStoreTagSpecs(specs))
	})
}

// AcknowledgeEdgeUpdate clears only the requested update confirmed by the Edge node.
func AcknowledgeEdgeUpdate(ctx context.Context, node *OpenFlareNode) error {
	return store.AcknowledgeEdgeUpdate(ctx, node)
}

// UpdateNodeColumns applies partial column updates on a node.
func UpdateNodeColumns(ctx context.Context, node *OpenFlareNode, changes map[string]any) error {
	return store.UpdateNodeColumns(ctx, node, changes)
}

// DeleteNode deletes a node row by primary key.
func DeleteNode(ctx context.Context, id uint) error {
	return store.DeleteNode(ctx, id)
}
