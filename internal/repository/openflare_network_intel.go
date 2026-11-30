// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

const (
	colNodeID              = "node_id"
	colClientASN           = "client_asn"
	colClientCountry       = "client_country"
	colClientRegion        = "client_region"
	colIPFamily            = "ip_family"
	colAggregationLevel    = "aggregation_level"
	colTCPRTTP50Ms         = "tcp_rtt_p50_ms"
	colTCPSampleCount      = "tcp_sample_count"
	colProbeRTTP50Ms       = "probe_rtt_p50_ms"
	colProbeSampleCount    = "probe_sample_count"
	colTraceRTTP50Ms       = "trace_rtt_p50_ms"
	colEffectiveRTTMs      = "effective_rtt_ms"
	colRTTEWMAms           = "rtt_ewma_ms"
	colDistinctPrefixCount = "distinct_prefix_count"
	colConfidence          = "confidence"
	colUpdatedAt           = "updated_at"
	colLastObservedAt      = "last_observed_at"
	colLastSeenAt          = "last_seen_at"
	colLastProbedAt        = "last_probed_at"
	colNextProbeAt         = "next_probe_at"
	colLastError           = "last_error"

	networkIntelDefaultPageSize = 20
	networkQualityBatchSize     = 200
	networkQualityMaxPageSize   = 200
	asTopologyMaxEdgeLimit      = 200
	tracerouteMaxPageSize       = 100
	probeTargetDefaultPageSize  = 20
	probeTargetMaxPageSize      = 200
	maxProbeErrorLen            = 512
	maxBackoffExponentShift     = 10
)
