// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/qualityapi"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

const (
	snapshotDirtyDebounce = 250 * time.Millisecond
	metricsLookbackWindow = 5 * time.Minute
	nodeStaleOnlineWindow = 90 * time.Second
	bitsPerByte           = 8.0
	percentScale          = 100.0
	bitsPerMegabit        = 1_000_000.0
	snapshotETagByteLen   = 16
)

// CompiledDNSSnapshot holds an immutable serialized snapshot payload.
type CompiledDNSSnapshot struct {
	RequiresCNAME bool
	Envelope      protocol.DNSSnapshotEnvelope
	JSONBytes     []byte
	ETag          string
}

// DNSSnapshotSettings contains the current settings needed to publish DNS snapshots.
type DNSSnapshotSettings struct {
	DelegationDomain string
	NSHosts          []string
	DefaultTTL       int
}

// DNSSnapshotManager compiles, versions, and caches the authoritative SmartDNS snapshot.
type DNSSnapshotManager struct {
	settings            func(context.Context) DNSSnapshotSettings
	lookupCountry       func(string) string
	mu                  sync.Mutex
	current             atomic.Pointer[CompiledDNSSnapshot]
	dirtyCh             chan struct{}
	lastQualityPtr      *qualityapi.CompactQualitySnapshot
	lastQualityJSON     json.RawMessage
	lastQualityHashJSON json.RawMessage
}

// NewDNSSnapshotManager creates an isolated manager using the given settings and GeoIP lookup.
func NewDNSSnapshotManager(settings func(context.Context) DNSSnapshotSettings, lookupCountry func(string) string) *DNSSnapshotManager {
	return &DNSSnapshotManager{settings: settings, lookupCountry: lookupCountry, dirtyCh: make(chan struct{}, 1)}
}

// Current returns the latest immutable snapshot bundle (or nil if never built).
func (m *DNSSnapshotManager) Current() *CompiledDNSSnapshot {
	if m == nil {
		return nil
	}
	return m.current.Load()
}

// NotifyDirty schedules an asynchronous snapshot rebuild with short debouncing.
func (m *DNSSnapshotManager) NotifyDirty() {
	if m == nil || m.dirtyCh == nil {
		return
	}
	select {
	case m.dirtyCh <- struct{}{}:
	default:
	}
}

// EnsureCurrent returns the cached snapshot or builds one synchronously on cold start.
func (m *DNSSnapshotManager) EnsureCurrent(ctx context.Context) (*CompiledDNSSnapshot, error) {
	if bundle := m.current.Load(); bundle != nil {
		return bundle, nil
	}
	return m.Build(ctx)
}

// Build compiles the authoritative SmartDNS snapshot from database state and qualityapi.
// It updates Version and broadcasts snapshot changes only when the semantic ETag changes.
func (m *DNSSnapshotManager) Build(ctx context.Context) (*CompiledDNSSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	env, contentETag, qualityWireJSON, err := m.assembleSnapshotEnvelope(ctx)
	if err != nil {
		return nil, err
	}

	prev := m.current.Load()
	if prev != nil && prev.ETag == contentETag {
		return prev, nil
	}

	version := uint64(1)
	if prev != nil {
		version = prev.Version() + 1
	}
	env.Version = version
	env.ETag = contentETag

	jsonBytes, err := marshalEnvelopeWithRawQuality(env, qualityWireJSON)
	if err != nil {
		return nil, err
	}
	bundle := &CompiledDNSSnapshot{
		Envelope:  *env,
		JSONBytes: jsonBytes,
		ETag:      contentETag,
	}
	bundle.RequiresCNAME, err = cpdns.ValidateSnapshotAliases(env)
	if err != nil {
		return nil, err
	}
	m.current.Store(bundle)

	if prev != nil {
		listener.EmitDNSSnapshotPublished(ctx, listener.DNSSnapshotPublished{})
	}
	return bundle, nil
}

// Version returns the snapshot bundle version.
func (b *CompiledDNSSnapshot) Version() uint64 {
	if b == nil {
		return 0
	}
	return b.Envelope.Version
}

// Start builds the initial snapshot and starts its background refresh loop.
func (m *DNSSnapshotManager) Start(ctx context.Context, readInterval func(context.Context) time.Duration) lifecycle.ShutdownFunc {
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	if _, err := m.Build(loopCtx); err != nil {
		logger.WarnF(loopCtx, "[SmartDNS] initial snapshot build failed: %v", err)
	}
	go m.runSnapshotLoop(loopCtx, done, readInterval)
	return func(ctx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (m *DNSSnapshotManager) runSnapshotLoop(loopCtx context.Context, done chan struct{}, readInterval func(context.Context) time.Duration) {
	interval := readInterval(loopCtx)
	defer close(done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-loopCtx.Done():
			return
		case <-m.dirtyCh:
			timer := time.NewTimer(snapshotDirtyDebounce)
			select {
			case <-loopCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			// Discard the duplicate wake-up queued during the debounce window.
			select {
			case <-m.dirtyCh:
			default:
			}
			if _, err := m.Build(loopCtx); err != nil {
				logger.WarnF(loopCtx, "[SmartDNS] reactive snapshot rebuild failed: %v", err)
			}
		case <-ticker.C:
			nextInterval := readInterval(loopCtx)
			if nextInterval != interval {
				interval = nextInterval
				ticker.Reset(interval)
			}
			if _, err := m.Build(loopCtx); err != nil {
				logger.WarnF(loopCtx, "[SmartDNS] periodic snapshot rebuild failed: %v", err)
			}
		}
	}
}

func (m *DNSSnapshotManager) assembleSnapshotEnvelope(ctx context.Context) (*protocol.DNSSnapshotEnvelope, string, json.RawMessage, error) {
	settings := m.settings(ctx)
	snapNodes, edgeNodeIDs, err := m.collectSnapshotNodes(ctx)
	if err != nil {
		return nil, "", nil, err
	}
	snapPolicies, err := cpdns.ListSnapshotPolicies(ctx)
	if err != nil {
		return nil, "", nil, err
	}
	domainRoutes, err := pointing.ListSmartDNSDomainRoutes(ctx)
	if err != nil {
		return nil, "", nil, err
	}
	qualitySnap := loadQualitySnapshotWithFallback(ctx, edgeNodeIDs)
	qualityWireJSON, qualityHashJSON, err := m.marshalQualitySnapshot(qualitySnap)
	if err != nil {
		return nil, "", nil, err
	}

	env := &protocol.DNSSnapshotEnvelope{
		GeneratedAt:      time.Now().UTC(),
		DelegationDomain: settings.DelegationDomain,
		NSHosts:          settings.NSHosts,
		DefaultTTL:       settings.DefaultTTL,
		Nodes:            snapNodes,
		Policies:         snapPolicies,
		DomainRoutes:     domainRoutes,
		Quality:          qualitySnap,
	}
	etag, err := computeSnapshotContentETag(env, qualityHashJSON)
	if err != nil {
		return nil, "", nil, err
	}
	return env, etag, qualityWireJSON, nil
}

func (m *DNSSnapshotManager) marshalQualitySnapshot(q *qualityapi.CompactQualitySnapshot) (wireJSON, hashJSON json.RawMessage, err error) {
	if q == nil {
		m.lastQualityPtr = nil
		m.lastQualityJSON = nil
		m.lastQualityHashJSON = nil
		return nil, nil, nil
	}
	if m.lastQualityPtr == q {
		return m.lastQualityJSON, m.lastQualityHashJSON, nil
	}
	wireBytes, err := json.Marshal(q)
	if err != nil {
		return nil, nil, err
	}
	qc := *q
	qc.GeneratedAt = time.Time{} // ignore build timestamp for ETag stability
	hashBytes, err := json.Marshal(&qc)
	if err != nil {
		return nil, nil, err
	}
	m.lastQualityPtr = q
	m.lastQualityJSON = json.RawMessage(wireBytes)
	m.lastQualityHashJSON = json.RawMessage(hashBytes)
	return m.lastQualityJSON, m.lastQualityHashJSON, nil
}

func marshalEnvelopeWithRawQuality(env *protocol.DNSSnapshotEnvelope, qualityWireJSON json.RawMessage) ([]byte, error) {
	// Keep field names, order, and JSON tags identical to protocol.DNSSnapshotEnvelope.
	type wireDNSSnapshotEnvelope struct {
		Version          uint64                            `json:"version"`
		ETag             string                            `json:"etag"`
		GeneratedAt      time.Time                         `json:"generated_at"`
		DelegationDomain string                            `json:"delegation_domain"`
		NSHosts          []string                          `json:"ns_hosts"`
		DefaultTTL       int                               `json:"default_ttl"`
		Nodes            []protocol.DNSSnapshotNode        `json:"nodes"`
		Policies         []protocol.DNSSnapshotPolicy      `json:"policies"`
		DomainRoutes     []protocol.DNSSnapshotDomainRoute `json:"domain_routes"`
		Quality          json.RawMessage                   `json:"quality"`
	}
	return json.Marshal(wireDNSSnapshotEnvelope{
		Version:          env.Version,
		ETag:             env.ETag,
		GeneratedAt:      env.GeneratedAt,
		DelegationDomain: env.DelegationDomain,
		NSHosts:          env.NSHosts,
		DefaultTTL:       env.DefaultTTL,
		Nodes:            env.Nodes,
		Policies:         env.Policies,
		DomainRoutes:     env.DomainRoutes,
		Quality:          qualityWireJSON,
	})
}

func (m *DNSSnapshotManager) collectSnapshotNodes(ctx context.Context) ([]protocol.DNSSnapshotNode, []string, error) {
	nodes, err := node.ListDNSCandidates(ctx)
	if err != nil {
		return nil, nil, err
	}
	nodeIDs := make([]string, 0, len(nodes))
	for _, n := range nodes {
		nodeIDs = append(nodeIDs, n.NodeID)
	}
	now := time.Now()
	metrics, err := observability.LatestNodeMetrics(ctx, nodeIDs, now.Add(-metricsLookbackWindow))
	if err != nil {
		logger.WarnF(ctx, "[SmartDNS] load DNS routing metrics: %v", err)
	}

	snapNodes := make([]protocol.DNSSnapshotNode, 0, len(nodes))
	for _, n := range nodes {
		metric, measured := metrics[n.NodeID]
		if !measured {
			metric.TCPConnections = n.Connections
		}
		snapNodes = append(snapNodes, buildSnapshotNode(n, metric, m.lookupCountry(n.IP), now))
	}
	return snapNodes, nodeIDs, nil
}

func buildSnapshotNode(n node.DNSCandidate, metric observability.NodeMetric, country string, now time.Time) protocol.DNSSnapshotNode {
	status := resolveSnapshotNodeStatus(n, now)
	snapTags := make([]protocol.DNSSnapshotTag, 0, len(n.Tags))
	for _, tag := range n.Tags {
		snapTags = append(snapTags, protocol.DNSSnapshotTag{
			Slug: tag.Key, Name: tag.Name, EffectiveWeight: tag.EffectiveWeight,
		})
	}

	cpuPct, memPct, bwMbps, activeConn := extractSnapshotNodeLoad(n, metric)
	capWeight := n.CapacityWeight
	if capWeight <= 0 {
		capWeight = cpdns.DefaultCapacityWeight
	}

	return protocol.DNSSnapshotNode{
		NodeID:                n.NodeID,
		Name:                  n.Name,
		IPv4Issue:             n.IPv4Issue,
		IPv6Issue:             n.IPv6Issue,
		IPv4:                  n.IPv4,
		IPv6:                  n.IPv6,
		Status:                status,
		Quarantined:           n.Quarantined,
		ASN:                   n.ASN,
		Country:               country,
		GeoLatitude:           n.GeoLatitude,
		GeoLongitude:          n.GeoLongitude,
		CapacityBandwidthMbps: n.CapacityBandwidthMbps,
		CapacityConnections:   n.CapacityConnections,
		CapacityWeight:        capWeight,
		CPUUsagePercent:       cpuPct,
		MemoryUsagePercent:    memPct,
		BandwidthMbps:         bwMbps,
		ActiveConnections:     activeConn,
		Tags:                  snapTags,
	}
}

func resolveSnapshotNodeStatus(n node.DNSCandidate, now time.Time) string {
	if n.Quarantined {
		return model.DNSInstanceStatusQuarantined
	}
	if n.LastSeenAt != nil && now.Sub(*n.LastSeenAt) > nodeStaleOnlineWindow && n.Status == model.DNSInstanceStatusOnline {
		return model.DNSInstanceStatusOffline
	}
	return n.Status
}

func extractSnapshotNodeLoad(n node.DNSCandidate, m observability.NodeMetric) (cpuPct, memPct, bwMbps float64, activeConn int64) {
	cpuPct = m.CPUUsagePercent
	if m.MemoryTotalBytes > 0 {
		memPct = float64(m.MemoryUsedBytes) / float64(m.MemoryTotalBytes) * percentScale
	}
	if m.NetOut > 0 {
		bwMbps = float64(m.NetOut) * bitsPerByte / bitsPerMegabit
	}
	return cpuPct, memPct, bwMbps, max(n.Connections, m.TCPConnections)
}

func loadQualitySnapshotWithFallback(ctx context.Context, edgeNodeIDs []string) *qualityapi.CompactQualitySnapshot {
	qualitySnap, qErr := qualityapi.Default().ExportSnapshot(ctx, edgeNodeIDs)
	if qErr == nil && qualitySnap != nil {
		return qualitySnap
	}
	if qErr != nil && !errors.Is(qErr, gorm.ErrRecordNotFound) {
		logger.WarnF(ctx, "[SmartDNS] qualityapi ExportSnapshot warning: %v", qErr)
	}
	fallback, _ := qualityapi.FallbackProvider{}.ExportSnapshot(ctx, edgeNodeIDs)
	return fallback
}

func computeSnapshotContentETag(env *protocol.DNSSnapshotEnvelope, qualityHashJSON json.RawMessage) (string, error) {
	type hashInput struct {
		DelegationDomain string                            `json:"delegation_domain"`
		NSHosts          []string                          `json:"ns_hosts"`
		DefaultTTL       int                               `json:"default_ttl"`
		Nodes            []protocol.DNSSnapshotNode        `json:"nodes"`
		Policies         []protocol.DNSSnapshotPolicy      `json:"policies"`
		DomainRoutes     []protocol.DNSSnapshotDomainRoute `json:"domain_routes"`
		Quality          json.RawMessage                   `json:"quality"`
	}
	b, err := json.Marshal(hashInput{
		DelegationDomain: env.DelegationDomain,
		NSHosts:          env.NSHosts,
		DefaultTTL:       env.DefaultTTL,
		Nodes:            env.Nodes,
		Policies:         env.Policies,
		DomainRoutes:     env.DomainRoutes,
		Quality:          qualityHashJSON,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:snapshotETagByteLen]) + `"`, nil
}
