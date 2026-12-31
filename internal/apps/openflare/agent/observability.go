// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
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

func validAccessBatches(batches []protocol.AccessLogBatch) bool {
	if batches == nil || len(batches) > maxHeartbeatBatches {
		return false
	}
	seen := make(map[string]struct{}, len(batches))
	total := 0
	for i := range batches {
		batch := &batches[i]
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
	// An idle Edge still needs a fresh detail scope.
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
			records, err := buildAccessRecords(ctx, node.NodeID, b.Logs, reportedAt, scope, quality(), readback)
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

// Access logs have their own receipt path; host metrics never wait for it.
func persistHeartbeatObservability(ctx context.Context, node *cpnode.OpenFlareNode, payload protocol.NodePayload, reportedAt time.Time) (factsStored bool) {
	if node == nil || strings.TrimSpace(node.NodeID) == "" {
		return false
	}
	nodeID := node.NodeID
	if payload.Profile == nil && payload.HostMetrics == nil && payload.HealthEvents == nil {
		return true
	}
	if err := orchestrator.PersistHeartbeatFacts(ctx, nodeID, payload.Profile, payload.HealthEvents, reportedAt); err != nil {
		zap.L().Error("persist heartbeat observability failed", zap.String("node_id", nodeID), zap.Error(err))
		return false
	}

	if err := observability.RecordHostMetrics(ctx, nodeID, payload.HostMetrics, reportedAt); err != nil {
		zap.L().Error("persist metric snapshot failed", zap.String("node_id", nodeID), zap.Error(err))
	}
	return true
}

// All batches on this heartbeat share one lazy publication lookup.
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

// Readback must reproduce the stored projection without reporting passive
// samples a second time. Never mutate a frozen batch while projecting it.
func buildAccessRecords(ctx context.Context, nodeID string, logs []protocol.NodeAccessLog, reportedAt time.Time, scope func() *publication.SiteScope, qualityEnabled, readback bool) ([]*model.OpenFlareAccessLog, error) {
	records := make([]*model.OpenFlareAccessLog, 0, len(logs))
	for i := range logs {
		item := &logs[i]
		wafAction, wafAudit, err := serializeWAFAudit(item.WAF)
		if err != nil {
			return nil, err
		}
		path := item.Path
		if end := strings.IndexAny(path, "?#"); end >= 0 {
			path = path[:end]
		}
		pathLimit := accessLogPathMaxLength
		if wafAction != "" {
			pathLimit = wafAuditPathLength
		}
		bytesSent := max(item.BytesSent, 0)
		requestLength := max(item.RequestLength, 0)
		requestTimeMs := max(item.RequestTimeMs, 0)
		normalizedIP, remoteIP := normalizeAccessLogIP(item.RemoteAddr)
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
			NodeID:         nodeID,
			LoggedAt:       accessLogTime(item, reportedAt),
			RemoteAddr:     strings.TrimSpace(item.RemoteAddr),
			Region:         resolveAccessLogRegion(ctx, remoteIP),
			Host:           strings.TrimSpace(item.Host),
			Path:           truncateForDatabase(path, pathLimit),
			WAFAction:      wafAction,
			WAFAudit:       wafAudit,
			UserAgent:      truncateForDatabase(item.UserAgent, accessLogUserAgentMaxLength),
			CacheStatus:    truncateForDatabase(item.CacheStatus, accessLogCacheStatusMaxLength),
			StatusCode:     item.StatusCode,
			BytesSent:      bytesSent,
			RequestLength:  requestLength,
			RequestTimeMs:  requestTimeMs,
			ClientASN:      clientASN,
			TCPRTTUs:       item.TCPRTTUs,
			OriginTCPRTTUs: item.OriginTCPRTTUs,
		}
		if item.OriginFetched {
			record.OriginFetched = true
			record.OriginBytes = min(item.OriginBytes, uint64(1<<63-1))
		}
		if item.CacheStatus == "-" || item.CacheStatus == "BYPASS" {
			switch item.CacheReason {
			case "site_disabled", "site_auth", "compute_policy", "site_bypass", "site_no_store",
				"node_disabled", "method", "authorization", "upgrade", "request_no_store",
				"path_mismatch", "set_cookie", "vary_all", "private", "response_no_store",
				"partial_response", "response_status", "invalid_metadata", "no_freshness",
				"local_response", "response_policy", "too_large", "storage_error", "cache_lock",
				"origin_error", "only_if_cached", "deferred", "cache_error", "bypass", "incomplete",
				"shared_cache_not_declared", "origin_auth_required", "unrecognized_request_header", "sensitive_cookie",
				"vary_cookie", "vary_client_ip", "vary_unsupported", "content_type_mismatch",
				"cache_excluded", "access_policy_changed", "signed_resource":
				record.CacheReason = item.CacheReason
			}
		}
		if item.Failure != nil && item.StatusCode >= 500 && item.StatusCode < 600 {
			attachRequestFailure(record, item.Failure)
		}
		attachRequestContext(record, item, normalizedIP, scope)
		if !readback && qualityEnabled && clientASN > 0 && item.TCPRTTUs > 0 {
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
	return records, nil
}

// Keep credentials, request paths and arbitrary diagnostic text out of access logs.
var failureOrigin = regexp.MustCompile(`^([a-zA-Z0-9][a-zA-Z0-9._-]{0,253}|\[[a-fA-F0-9:.]{2,45}\]):([0-9]{1,5})$`)

func attachRequestFailure(record *model.OpenFlareAccessLog, failure *protocol.RequestFailure) {
	switch failure.Reason {
	case "origin_dns", "origin_unavailable", "origin_invalid", "origin_response",
		"origin_refused", "origin_no_route", "origin_connect_timeout", "origin_connect",
		"origin_tls_timeout", "origin_tls", "origin_certificate", "origin_read_timeout",
		"origin_write_timeout", "origin_read", "origin_write", "origin_closed",
		"origin_protocol", "origin_failed", "compute_response", "compute_timeout",
		"compute_unavailable", "tunnel_unavailable", "edge_config", "default_site",
		"edge_tls", "connection_limit", "waf_response", "waf_failed", "waf_capacity",
		"challenge_unavailable", "cache_miss", "pages_unavailable", "edge_response", "edge_internal":
		record.ErrorReason = failure.Reason
	default:
		return
	}
	if match := failureOrigin.FindStringSubmatch(failure.Origin); match != nil {
		if port, err := strconv.ParseUint(match[2], 10, 16); err == nil && port != 0 {
			record.ErrorOrigin = failure.Origin
			record.OriginAttempts = failure.Attempts
		}
	}
}

// A partial or old report can still contribute to traffic totals. Never invent
// identifiers, attribute a direct connection, or derive a start from its duration.
func attachRequestContext(record *model.OpenFlareAccessLog, item *protocol.NodeAccessLog, clientIP string, scope func() *publication.SiteScope) {
	if protocol.ValidLogID(item.RequestID) {
		record.RequestID = item.RequestID
		attachDetectionEvents(record, item.Detections, item.WAF)
		record.HTTPMethod = string(item.HTTPMethod)
		if item.DetailState != protocol.DetailCollected || record.WAFAction != "" {
			record.DetailState = string(item.DetailState)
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
	if clientIP == "" {
		return
	}
	peer := clientIP
	if item.PeerAddr != item.RemoteAddr {
		peer, _ = normalizeAccessLogIP(item.PeerAddr)
	}
	if peer == "" || (!item.ForwardedClientIP && peer != clientIP) {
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
