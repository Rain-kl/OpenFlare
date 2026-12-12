// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netquality"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/orchestrator"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"

	"github.com/Rain-kl/OpenFlare/internal/model"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
	"go.uber.org/zap"
)

const (
	maxHeartbeatItems             = 1024
	maxHeartbeatBatches           = 64
	accessLogPathMaxLength        = 100
	accessLogUserAgentMaxLength   = 512
	accessLogCacheStatusMaxLength = 32
)

func validAccessBatches(payload protocol.NodePayload) bool {
	if payload.AccessLogBatches == nil {
		return true
	}
	if len(payload.AccessLogBatches) > maxHeartbeatBatches || len(payload.AccessLogs) > 0 {
		return false
	}
	for _, record := range payload.Buffered {
		if len(record.AccessLogs) > 0 {
			return false
		}
	}
	seen := make(map[string]struct{}, len(payload.AccessLogBatches))
	total := 0
	for i := range payload.AccessLogBatches {
		batch := &payload.AccessLogBatches[i]
		if !protocol.ValidLogID(batch.BatchID) || batch.IssuedAt <= 0 || len(batch.Logs) == 0 || len(batch.Logs) > logstore.MaxAccessBatchItems {
			return false
		}
		if _, ok := seen[batch.BatchID]; ok {
			return false
		}
		seen[batch.BatchID] = struct{}{}
		total += len(batch.Logs)
	}
	return total <= maxHeartbeatItems
}

// Limit receipt reads and enrichment across the entire heartbeat, not per batch.
const accessReceiptBudget = 200 * time.Millisecond

// An empty receipt list on an otherwise healthy heartbeat means "retain".
// Never derive a node identity from the logs, or acknowledge a failed sibling.
func submitAccessBatches(ctx context.Context, node *cpnode.OpenFlareNode, payload protocol.NodePayload, reportedAt time.Time) ([]string, string) {
	batches := payload.AccessLogBatches
	if batches == nil || node == nil || node.NodeType != nodeTypeEdge || node.Engine != enginePingora || node.IsQuarantined() {
		return nil, ""
	}
	ctx, cancel := context.WithTimeout(ctx, accessReceiptBudget)
	defer cancel()
	// An empty batch array explicitly advertises receipt support on an idle Edge.
	policy := readDetailPolicy(ctx, reportedAt)
	var receipts []string
	scope := requestSiteScope(ctx, node)
	quality := sync.OnceValue(func() bool { return settings.IsNetworkQualityEnabled(ctx) })
	for i := range batches {
		if ctx.Err() != nil {
			break
		}
		b := &batches[i]
		d := logstore.AccessDelivery{NodeID: node.NodeID, BatchID: b.BatchID, IssuedAt: b.IssuedAt, Digest: b.Digest, ItemCount: len(b.Logs)}
		committed, err := logstore.SubmitAccessDelivery(ctx, d, func(readback bool) ([]*model.OpenFlareAccessLog, error) {
			content := summaryOnly
			if readback {
				content = verifySummary
			}
			records, err := buildAccessRecords(ctx, node.NodeID, b.Logs, nil, reportedAt, scope, quality(), content)
			if err == nil && !readback {
				policy.attach(payload.AccessLogDetails, b, records)
			}
			return records, err
		})
		if err != nil {
			zap.L().Warn("access delivery retained at edge", zap.String("node_id", node.NodeID), zap.String("batch_id", b.BatchID), zap.String("error_type", fmt.Sprintf("%T", err)))
		} else if committed {
			receipts = append(receipts, b.BatchID)
		}
	}
	return receipts, policy.scope
}

// persistHeartbeatObservability stores profile, host metrics, and access logs.
func persistHeartbeatObservability(ctx context.Context, node *cpnode.OpenFlareNode, payload protocol.NodePayload, reportedAt time.Time) {
	if node == nil || strings.TrimSpace(node.NodeID) == "" {
		return
	}
	nodeID := node.NodeID
	if payload.Profile == nil &&
		payload.HostMetrics == nil &&
		len(payload.AccessLogs) == 0 &&
		len(payload.Buffered) == 0 &&
		payload.HealthEvents == nil {
		return
	}

	accessLogRecords, err := buildNodeAccessLogRecords(ctx, node, payload.AccessLogs, payload.Buffered, reportedAt)
	if err != nil {
		zap.L().Error("build heartbeat access logs failed", zap.String("node_id", nodeID), zap.Error(err))
		return
	}

	if err := orchestrator.PersistHeartbeatFacts(ctx, nodeID, payload.Profile, payload.HealthEvents, reportedAt); err != nil {
		zap.L().Error("persist heartbeat observability failed", zap.String("node_id", nodeID), zap.Error(err))
		return
	}

	if err := persistBufferedObservability(ctx, nodeID, payload.Buffered, reportedAt); err != nil {
		zap.L().Error("persist buffered observability failed", zap.String("node_id", nodeID), zap.Error(err))
	}
	if err := observability.RecordHostMetrics(ctx, nodeID, payload.HostMetrics, reportedAt); err != nil {
		zap.L().Error("persist metric snapshot failed", zap.String("node_id", nodeID), zap.Error(err))
	}

	if err := persistNodeAccessLogs(ctx, accessLogRecords); err != nil {
		zap.L().Error("persist heartbeat access logs failed", zap.String("node_id", nodeID), zap.Error(err))
	}
}

func persistBufferedObservability(ctx context.Context, nodeID string, records []protocol.BufferedObservabilityRecord, reportedAt time.Time) error {
	for _, record := range records {
		if err := observability.RecordHostMetrics(ctx, nodeID, record.HostMetrics, reportedAt); err != nil {
			return err
		}
	}
	return nil
}

// Buffered and direct logs share a single lookup. Old agents, missing route
// claims and non-edge nodes do not query site publications.
func requestSiteScope(ctx context.Context, node *cpnode.OpenFlareNode) func() *publication.SiteScope {
	return sync.OnceValue(func() *publication.SiteScope {
		if node.NodeType != nodeTypeEdge || node.Engine != enginePingora || node.IsQuarantined() {
			return nil
		}
		sites, err := publication.ActiveSiteScope(ctx)
		if err != nil && !isActiveConfigNotFound(err) {
			zap.L().Error("load published site scope failed", zap.String("node_id", node.NodeID), zap.Error(err))
		}
		return sites
	})
}

func buildNodeAccessLogRecords(ctx context.Context, node *cpnode.OpenFlareNode, direct []protocol.NodeAccessLog, buffered []protocol.BufferedObservabilityRecord, reportedAt time.Time) ([]*model.OpenFlareAccessLog, error) {
	if len(direct) == 0 && len(buffered) == 0 {
		return nil, nil
	}
	return buildAccessRecords(ctx, node.NodeID, direct, buffered, reportedAt, requestSiteScope(ctx, node), settings.IsNetworkQualityEnabled(ctx), legacyPreview)
}

type accessContent uint8

const (
	summaryOnly accessContent = iota
	legacyPreview
	verifySummary
)

// Request previews and query strings have a different lifetime and access
// policy. Keep them out of the summary at the producer, before admission.
func requestSummary(item protocol.NodeAccessLog) protocol.NodeAccessLog {
	if end := strings.IndexAny(item.Path, "?#"); end >= 0 {
		item.Path = item.Path[:end]
	}
	if item.WAF != nil {
		item.WAF = &protocol.WAFAudit{WAFAuditSummary: item.WAF.WAFAuditSummary}
	}
	return item
}

// Reuse the same publication and quality setting across all batches in one heartbeat.
func buildAccessRecords(ctx context.Context, nodeID string, direct []protocol.NodeAccessLog, buffered []protocol.BufferedObservabilityRecord, reportedAt time.Time, scope func() *publication.SiteScope, qualityEnabled bool, content accessContent) ([]*model.OpenFlareAccessLog, error) {
	total := len(direct)
	for _, record := range buffered {
		total += len(record.AccessLogs)
	}
	if total == 0 {
		return nil, nil
	}

	records := make([]*model.OpenFlareAccessLog, 0, total)
	appendLogs := func(logs []protocol.NodeAccessLog) error {
		for _, item := range logs {
			if content != legacyPreview {
				item = requestSummary(item)
			}
			wafAction, wafAudit, err := serializeWAFAudit(item.WAF)
			if err != nil {
				return err
			}
			path := truncateForDatabase(strings.TrimSpace(item.Path), accessLogPathMaxLength)
			if wafAction != "" {
				path = attackRequestPath(item.Path)
			}
			bytesSent := max(item.BytesSent, 0)
			requestLength := max(item.RequestLength, 0)
			requestTimeMs := max(item.RequestTimeMs, 0)
			normalizedIP := normalizeAccessLogIP(item.RemoteAddr)
			var clientASN uint32
			var clientCountry, clientRegion, ipFamily, geoSource string
			var clientLat, clientLon *float64
			var geoAccuracyKm float64
			if qualityEnabled && normalizedIP != "" {
				ipFamily = pkgnetintel.DetectIPFamily(normalizedIP)
				if lookup := netintel.LookupIP(normalizedIP); lookup != nil {
					clientASN = lookup.ASN
					clientCountry = lookup.CountryISO
					clientRegion = lookup.RegionCode
					clientLat = lookup.Latitude
					clientLon = lookup.Longitude
					geoAccuracyKm = lookup.AccuracyRadiusKm
					geoSource = lookup.GeoSource
				}
			}
			record := &model.OpenFlareAccessLog{
				NodeID:        nodeID,
				LoggedAt:      accessLogTime(&item, reportedAt),
				RemoteAddr:    strings.TrimSpace(item.RemoteAddr),
				Region:        resolveAccessLogRegion(ctx, item.RemoteAddr),
				Host:          strings.TrimSpace(item.Host),
				Path:          path,
				WAFAction:     wafAction,
				WAFAudit:      wafAudit,
				UserAgent:     truncateForDatabase(strings.TrimSpace(item.UserAgent), accessLogUserAgentMaxLength),
				CacheStatus:   truncateForDatabase(strings.TrimSpace(item.CacheStatus), accessLogCacheStatusMaxLength),
				StatusCode:    item.StatusCode,
				BytesSent:     bytesSent,
				RequestLength: requestLength,
				RequestTimeMs: requestTimeMs,
				ClientASN:     clientASN,
				TCPRTTUs:      item.TCPRTTUs,
			}
			attachRequestContext(record, &item, normalizedIP, content, scope)
			if content != verifySummary && qualityEnabled && clientASN > 0 && item.TCPRTTUs > 0 {
				netquality.RecordPassiveSampleInput(ctx, netquality.PassiveSampleInput{
					NodeID:        nodeID,
					ClientIP:      normalizedIP,
					ClientASN:     clientASN,
					ClientCountry: clientCountry,
					ClientRegion:  clientRegion,
					IPFamily:      ipFamily,
					ClientLat:     clientLat,
					ClientLon:     clientLon,
					GeoAccuracyKm: geoAccuracyKm,
					GeoSource:     geoSource,
					TCPRTTUs:      item.TCPRTTUs,
					TCPMinRTTUs:   item.TCPMinRTTUs,
					TCPRetrans:    item.TCPRetrans,
					TCPSegsOut:    item.TCPSegsOut,
					TLSHandshake:  item.TLSHandshakeMs,
				})
			}
			records = append(records, record)
		}
		return nil
	}
	if err := appendLogs(direct); err != nil {
		return nil, err
	}
	for _, record := range buffered {
		if err := appendLogs(record.AccessLogs); err != nil {
			return nil, err
		}
	}
	return records, nil
}

func persistNodeAccessLogs(ctx context.Context, records []*model.OpenFlareAccessLog) error {
	if len(records) == 0 {
		return nil
	}
	return observability.InsertAccessLogsBatch(ctx, records)
}

// A partial or old report can still contribute to traffic totals. Never invent
// identifiers, attribute a direct connection, or derive a start from its duration.
func attachRequestContext(record *model.OpenFlareAccessLog, item *protocol.NodeAccessLog, clientIP string, content accessContent, scope func() *publication.SiteScope) {
	if protocol.ValidLogID(item.RequestID) {
		record.RequestID = item.RequestID
		attachDetectionEvents(record, item.Detections)
		// New optional metadata must not alter a legacy projection or grant an
		// attachment to a request without a recorded security action.
		if content != legacyPreview {
			record.HTTPMethod = string(item.HTTPMethod)
			if item.DetailState != protocol.DetailCollected || record.WAFAction != "" {
				record.DetailState = string(item.DetailState)
			}
		}
		if match := item.SiteMatch; match != nil && scope().Confirms(record.Host, match) {
			record.SiteRouteID = match.RouteID
			record.SiteReleaseSequence = match.ReleaseSequence
			record.SitePayloadChecksum = match.PayloadChecksum
		}
	}
	if item.StartedAtUnixUs > 0 && item.StartedAtUnixUs <= record.LoggedAt.UnixMicro() {
		record.StartedAtUnixUs = item.StartedAtUnixUs
	}
	peer := normalizeAccessLogIP(item.PeerAddr)
	if peer == "" || clientIP == "" || (!item.ForwardedClientIP && peer != clientIP) {
		return
	}
	record.PeerAddr = peer
	record.ClientIPSource = "peer"
	if item.ForwardedClientIP {
		record.ClientIPSource = "trusted_proxy"
	}
}

func accessLogTime(item *protocol.NodeAccessLog, reportedAt time.Time) time.Time {
	// Preserve the same second (and date partition) during rolling upgrades.
	// The three stores share the signed nanosecond range at microsecond precision.
	const maxMicros = math.MaxInt64 / int64(time.Microsecond)
	const microsPerSecond = int64(time.Second / time.Microsecond)
	seconds, micros := item.LoggedAtUnix, item.LoggedAtUnixUs
	if micros > 0 && micros <= maxMicros && (seconds == 0 || micros/microsPerSecond == seconds) {
		return time.UnixMicro(micros).UTC()
	}
	if seconds > 0 && seconds <= maxMicros/microsPerSecond {
		return time.Unix(seconds, 0).UTC()
	}
	return reportedAt.UTC().Truncate(time.Microsecond)
}

// MarshalJSON serializes a value for database JSON columns.
func MarshalJSON(value any) string {
	return marshalJSON(value)
}

func marshalJSON(value any) string {
	if value == nil {
		return ""
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(raw)
}
