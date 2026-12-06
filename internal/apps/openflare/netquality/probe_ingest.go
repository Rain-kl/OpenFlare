// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netquality

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"
	qualitytypes "github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/types"

	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	"github.com/Rain-kl/OpenFlare/pkg/geoip/iputil"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

const (
	probeKindTraceroute = "traceroute"
	probeKindPingBatch  = "ping_batch"
)

// EnrichedTracerouteHop represents a traceroute hop enriched with geolocation, ASN, and bgp.tools tags.
type EnrichedTracerouteHop struct {
	protocol.TracerouteHop
	CountryISO string   `json:"country_iso,omitempty"`
	RegionCode string   `json:"region_code,omitempty"`
	CityName   string   `json:"city_name,omitempty"`
	ASN        uint32   `json:"asn,omitempty"`
	ASNName    string   `json:"asn_name,omitempty"`
	ASNTags    []string `json:"asn_tags,omitempty"`
}

// IngestProbeResult records completed traceroute and batch ping observations into
// of_as_topology_edges, of_traceroute_records, and of_network_quality_samples.
func IngestProbeResult(ctx context.Context, nodeID string, payload protocol.NetProbeResultPayload) {
	defer func() {
		if r := recover(); r != nil {
			logger.ErrorF(ctx, "[NetQuality] IngestProbeResult panic recovered: %v", r)
		}
	}()

	trimmedNode := strings.TrimSpace(nodeID)
	if trimmedNode == "" || !db.Available(ctx) {
		return
	}

	qualityEnabled := settings.IsNetworkQualityEnabled(ctx)
	cleanProbeID := strings.TrimSpace(payload.ProbeID)
	if !qualityEnabled {
		consumeAutoProbeMeta(cleanProbeID)
		if payload.Kind == probeKindTraceroute && payload.Traceroute != nil &&
			!strings.HasPrefix(cleanProbeID, autoProbeIDPrefix) {
			ingestTracerouteResult(ctx, trimmedNode, cleanProbeID, payload.Traceroute, false)
		}
		return
	}

	switch payload.Kind {
	case probeKindTraceroute:
		if payload.Traceroute != nil {
			ingestTracerouteResult(ctx, trimmedNode, cleanProbeID, payload.Traceroute, true)
		} else {
			consumeAutoProbeMeta(cleanProbeID)
		}
	case probeKindPingBatch:
		if payload.Ping != nil {
			ingestPingBatchResult(ctx, trimmedNode, cleanProbeID, payload.Ping)
		} else {
			consumeAutoProbeMeta(cleanProbeID)
		}
	}
}

func resolveEffectiveAnycastStatus(ctx context.Context, lookupIP, mmdbAnycast string, metaAnycast string) string {
	if strings.EqualFold(metaAnycast, pkgnetintel.AnycastStatusConfirmed) ||
		strings.EqualFold(mmdbAnycast, pkgnetintel.AnycastStatusConfirmed) {
		return pkgnetintel.AnycastStatusConfirmed
	}
	if lookupIP != "" {
		if target, err := networkquality.GetOpenFlareProbeTargetByEndpoint(ctx, lookupIP, networkquality.ProbeProtoICMP, 0); err == nil &&
			target != nil && strings.EqualFold(target.AnycastStatus, pkgnetintel.AnycastStatusConfirmed) {
			return pkgnetintel.AnycastStatusConfirmed
		}
	}
	if mmdbAnycast != "" {
		return mmdbAnycast
	}
	return metaAnycast
}

func extractTracerouteASPathAndEdges(hops []EnrichedTracerouteHop, seenAt time.Time) ([]uint32, []qualitytypes.ObservedASEdge) {
	asPath := make([]uint32, 0, len(hops))
	var edges []qualitytypes.ObservedASEdge
	var prevASN uint32
	var prevRTT float64
	for _, hop := range hops {
		if hop.ASN == 0 {
			continue
		}
		if len(asPath) == 0 || asPath[len(asPath)-1] != hop.ASN {
			asPath = append(asPath, hop.ASN)
		}
		var hopRTT float64
		if hop.AvgMs != nil {
			hopRTT = *hop.AvgMs
		}
		if prevASN != 0 && prevASN != hop.ASN {
			edges = append(edges, qualitytypes.ObservedASEdge{
				SrcASN:   prevASN,
				DstASN:   hop.ASN,
				EdgeType: "observed",
				HopRTTMs: round2(math.Max(0, hopRTT-prevRTT)),
				SeenAt:   seenAt,
			})
		}
		prevASN = hop.ASN
		prevRTT = hopRTT
	}
	return asPath, edges
}

func ingestTracerouteResult(ctx context.Context, nodeID, probeID string, tr *protocol.TracerouteResult, qualityEnabled bool) {
	cleanProbeID := strings.TrimSpace(probeID)
	var meta autoProbeTargetMeta
	if qualityEnabled {
		meta, _ = consumeAutoProbeMeta(cleanProbeID)
	}

	enrichedHops := EnrichTracerouteHops(tr.Hops)
	seenAt := time.Now().UTC()
	var asPath []uint32
	var edges []qualitytypes.ObservedASEdge
	if qualityEnabled {
		asPath, edges = extractTracerouteASPathAndEdges(enrichedHops, seenAt)
	}

	lookupIP := strings.TrimSpace(tr.ResolvedIP)
	if lookupIP == "" {
		lookupIP = strings.TrimSpace(tr.Target)
	}
	ipFamily := pkgnetintel.DetectIPFamily(lookupIP)
	var geoRes *pkgnetintel.IPLookupResult
	if qualityEnabled && lookupIP != "" {
		geoRes = netintel.LookupIP(lookupIP)
	}
	targetMeta := extractTracerouteTargetGeo(geoRes)
	if targetMeta.country == "" {
		targetMeta.country = lookupCountryFromGeoIP(lookupIP)
	}

	var effectiveAnycast string
	if qualityEnabled {
		effectiveAnycast = resolveEffectiveAnycastStatus(ctx, lookupIP, targetMeta.anycastStatus, meta.anycastStatus)
		if len(edges) > 0 && effectiveAnycast != pkgnetintel.AnycastStatusConfirmed {
			if err := networkquality.UpsertOpenFlareASTopologyEdges(ctx, edges); err != nil {
				logger.WarnF(ctx, "[NetQuality] upsert AS topology edges failed (node=%s): %v", nodeID, err)
			}
		}
	}

	persistTracerouteRecordAndOutcome(ctx, nodeID, cleanProbeID, meta, tr, lookupIP, ipFamily, targetMeta, enrichedHops, asPath, seenAt, qualityEnabled)

	trSuccess := tr.Reached && tr.TotalRTTMs > 0
	if qualityEnabled && targetMeta.asn > 0 && trSuccess && effectiveAnycast != pkgnetintel.AnycastStatusConfirmed {
		persistTracerouteQualitySample(ctx, nodeID, tr, lookupIP, ipFamily, targetMeta, seenAt)
	}
}

type tracerouteTargetGeo struct {
	asn           uint32
	country       string
	region        string
	lat           *float64
	lon           *float64
	accuracyKm    float64
	geoSource     string
	anycastStatus string
}

func extractTracerouteTargetGeo(res *pkgnetintel.IPLookupResult) tracerouteTargetGeo {
	if res == nil {
		return tracerouteTargetGeo{}
	}
	return tracerouteTargetGeo{
		asn:           res.ASN,
		country:       res.CountryISO,
		region:        res.RegionCode,
		lat:           res.Latitude,
		lon:           res.Longitude,
		accuracyKm:    res.AccuracyRadiusKm,
		geoSource:     res.GeoSource,
		anycastStatus: res.AnycastStatus,
	}
}

func persistTracerouteRecordAndOutcome(
	ctx context.Context,
	nodeID string,
	cleanProbeID string,
	meta autoProbeTargetMeta,
	tr *protocol.TracerouteResult,
	lookupIP string,
	ipFamily string,
	targetMeta tracerouteTargetGeo,
	enrichedHops []EnrichedTracerouteHop,
	asPath []uint32,
	seenAt time.Time,
	qualityEnabled bool,
) {
	triggerType := networkquality.TracerouteTriggerManual
	if strings.HasPrefix(cleanProbeID, autoProbeIDPrefix) {
		triggerType = networkquality.TracerouteTriggerAuto
	}
	hopsJSON, _ := json.Marshal(enrichedHops)
	record := &networkquality.OpenFlareTracerouteRecord{
		TaskID:        cleanProbeID,
		TriggerType:   triggerType,
		NodeID:        nodeID,
		Target:        strings.TrimSpace(tr.Target),
		ResolvedIP:    strings.TrimSpace(tr.ResolvedIP),
		TargetASN:     targetMeta.asn,
		TargetCountry: targetMeta.country,
		TargetRegion:  targetMeta.region,
		IPFamily:      ipFamily,
		Protocol:      strings.TrimSpace(tr.Protocol),
		HopCount:      int(tr.HopCount),
		Reached:       tr.Reached,
		TotalRTTMs:    round2(tr.TotalRTTMs),
		HopsJSON:      string(hopsJSON),
		ASPathJSON:    encodeUint32SliceJSON(asPath),
		ErrorMessage:  strings.TrimSpace(tr.Error),
	}
	if err := networkquality.CreateOpenFlareTracerouteRecord(ctx, record); err != nil {
		logger.WarnF(ctx, "[NetQuality] persist traceroute record failed (node=%s): %v", nodeID, err)
	}
	if !qualityEnabled {
		return
	}

	trSuccess := tr.Reached && tr.TotalRTTMs > 0
	errMsg := strings.TrimSpace(tr.Error)
	if !trSuccess && errMsg == "" {
		errMsg = "traceroute target unreachable or timed out"
	}
	if err := networkquality.RecordOpenFlareProbeTargetOutcome(
		ctx, meta.targetID, nodeID, lookupIP, tr.Protocol, meta.port,
		trSuccess, round2(tr.TotalRTTMs), errMsg, seenAt, autoProbeBackoffBase, autoProbeBackoffMax,
	); err != nil {
		logger.WarnF(ctx, "[NetQuality] update probe target state failed (node=%s): %v", nodeID, err)
	}
}

func persistTracerouteQualitySample(
	ctx context.Context,
	nodeID string,
	tr *protocol.TracerouteResult,
	lookupIP string,
	ipFamily string,
	targetMeta tracerouteTargetGeo,
	seenAt time.Time,
) {
	var lossRate float64
	if len(tr.Hops) > 0 {
		last := tr.Hops[len(tr.Hops)-1]
		lossRate = math.Min(1.0, math.Max(0, last.LossPct/percentDivisor))
	}
	var hist LogHistogram64
	hist.Add(tr.TotalRTTMs)
	var sketch PrefixSketch
	sketch.AddIP(lookupIP)

	sample := &model.OpenFlareNetworkQualitySample{
		NodeID:              nodeID,
		NodeASN:             lookupCachedNodeASNs(ctx)[nodeID],
		ClientASN:           targetMeta.asn,
		ClientCountry:       targetMeta.country,
		ClientRegion:        targetMeta.region,
		IPFamily:            ipFamily,
		StatsVersion:        networkquality.StatsVersionHist64,
		Source:              networkquality.SourceTraceroute,
		SampleCount:         1,
		RTTMinMs:            round2(tr.TotalRTTMs),
		RTTP50Ms:            round2(tr.TotalRTTMs),
		RTTP95Ms:            round2(tr.TotalRTTMs),
		RTTHist:             hist.Encode(),
		PrefixSketch:        sketch.Encode(),
		DistinctPrefixCount: sketch.DistinctCount(),
		ClientLat:           targetMeta.lat,
		ClientLon:           targetMeta.lon,
		GeoAccuracyKm:       targetMeta.accuracyKm,
		GeoSource:           targetMeta.geoSource,
		LossRate:            round4(lossRate),
		HopCount:            int(tr.HopCount),
		CapturedAt:          seenAt,
	}
	if err := networkquality.InsertOpenFlareNetworkQualitySample(ctx, sample); err != nil {
		logger.WarnF(ctx, "[NetQuality] insert traceroute sample failed (node=%s): %v", nodeID, err)
	}
}

func ingestPingBatchResult(ctx context.Context, nodeID, probeID string, ping *protocol.PingBatchResult) {
	meta, _ := consumeAutoProbeMeta(strings.TrimSpace(probeID))
	lookupIP := strings.TrimSpace(ping.ResolvedIP)
	if lookupIP == "" {
		lookupIP = strings.TrimSpace(ping.Target)
	}
	now := time.Now().UTC()
	pingSuccess := ping.Received > 0 && ping.AvgMs > 0
	errMsg := strings.TrimSpace(ping.Error)
	if !pingSuccess && errMsg == "" {
		errMsg = "all ping probes timed out or failed"
	}
	if err := networkquality.RecordOpenFlareProbeTargetOutcome(
		ctx, meta.targetID, nodeID, lookupIP, ping.Protocol, meta.port,
		pingSuccess, round2(ping.AvgMs), errMsg, now, autoProbeBackoffBase, autoProbeBackoffMax,
	); err != nil {
		logger.WarnF(ctx, "[NetQuality] update ping probe target state failed (node=%s): %v", nodeID, err)
	}
	if !pingSuccess {
		// Never persist 0ms or unreachable outcomes into quality samples or matrix rows.
		return
	}

	res := netintel.LookupIP(lookupIP)
	if res == nil || res.ASN == 0 {
		return
	}
	if resolveEffectiveAnycastStatus(ctx, lookupIP, res.AnycastStatus, meta.anycastStatus) == pkgnetintel.AnycastStatusConfirmed {
		return
	}

	source := networkquality.SourceICMPActive
	if strings.EqualFold(strings.TrimSpace(ping.Protocol), "tcp") {
		source = networkquality.SourceTCPActive
	}

	var hist LogHistogram64
	for _, s := range ping.Samples {
		if s.Success && s.RTTMs > 0 {
			hist.Add(float64(s.RTTMs))
		}
	}
	if hist.Count == 0 {
		hist.Add(ping.AvgMs)
	}
	var sketch PrefixSketch
	sketch.AddIP(lookupIP)

	p50 := hist.Quantile(percentileMedian)
	p95 := hist.Quantile(percentileP95)
	if ping.P95Ms > 0 && len(ping.Samples) == 0 {
		p50 = ping.AvgMs
		p95 = ping.P95Ms
	}

	sample := &model.OpenFlareNetworkQualitySample{
		NodeID:              nodeID,
		NodeASN:             lookupCachedNodeASNs(ctx)[nodeID],
		ClientASN:           res.ASN,
		ClientCountry:       res.CountryISO,
		ClientRegion:        res.RegionCode,
		IPFamily:            pkgnetintel.DetectIPFamily(lookupIP),
		StatsVersion:        networkquality.StatsVersionHist64,
		Source:              source,
		SampleCount:         max(1, int(ping.Received)),
		RTTMinMs:            round2(ping.MinMs),
		RTTP50Ms:            round2(p50),
		RTTP95Ms:            round2(p95),
		RTTHist:             hist.Encode(),
		PrefixSketch:        sketch.Encode(),
		DistinctPrefixCount: sketch.DistinctCount(),
		ClientLat:           res.Latitude,
		ClientLon:           res.Longitude,
		GeoAccuracyKm:       res.AccuracyRadiusKm,
		GeoSource:           res.GeoSource,
		LossRate:            round4(math.Min(1.0, math.Max(0, ping.LossRate/percentDivisor))),
		CapturedAt:          now,
	}
	if err := networkquality.InsertOpenFlareNetworkQualitySample(ctx, sample); err != nil {
		logger.WarnF(ctx, "[NetQuality] insert ping_batch sample failed (node=%s): %v", nodeID, err)
	}
}

// EnrichTracerouteHops annotates each traceroute hop with geolocation, ASN, org, and bgp.tools tags.
func EnrichTracerouteHops(hops []protocol.TracerouteHop) []EnrichedTracerouteHop {
	out := make([]EnrichedTracerouteHop, len(hops))
	for i, hop := range hops {
		enriched := EnrichedTracerouteHop{TracerouteHop: hop}
		ip := strings.TrimSpace(hop.IP)
		if ip != "" {
			if res := netintel.LookupIP(ip); res != nil {
				enriched.CountryISO = res.CountryISO
				enriched.RegionCode = res.RegionCode
				enriched.CityName = res.CityName
				enriched.ASN = res.ASN
				enriched.ASNName = res.ASNName
				enriched.ASNTags = res.ASNTags
			}
			if enriched.CountryISO == "" {
				enriched.CountryISO = lookupCountryFromGeoIP(ip)
			}
		}
		out[i] = enriched
	}
	return out
}

func lookupCountryFromGeoIP(rawIP string) string {
	parsed := net.ParseIP(strings.TrimSpace(rawIP))
	if parsed == nil || !iputil.IsPublic(parsed) {
		return ""
	}
	info, err := ofgeoip.GeoInfoFromIP(parsed)
	if err != nil || info == nil {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(info.ISOCode))
}
