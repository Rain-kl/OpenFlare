// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package qualityapi defines the stable anti-corruption contract between SmartDNS
// and underlying network quality estimation / measurement engines.
package qualityapi

import (
	"time"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const (
	// CompactSnapshotSchemaVersion is the wire schema version for CompactQualitySnapshot.
	CompactSnapshotSchemaVersion = protocol.CompactSnapshotSchemaVersion

	// SourceTierMeasuredRegion indicates direct region-level empirical measurements.
	SourceTierMeasuredRegion = "measured_region"
	// SourceTierMeasuredCountry indicates direct country-level empirical measurements.
	SourceTierMeasuredCountry = "measured_country"
	// SourceTierInferred indicates residual/similarity/sibling inference without direct measurement.
	SourceTierInferred = "inferred"
	// SourceTierGeoPrior indicates a pure geographic or unknown baseline fallback.
	SourceTierGeoPrior = "geo_prior"

	// DefaultUnknownRTTMs is the conservative baseline RTT returned when no topology or geo data exists.
	DefaultUnknownRTTMs = 120.0
	// DefaultUnknownP95Ms is the conservative P95 RTT returned when no topology or geo data exists.
	DefaultUnknownP95Ms = 150.0
	// DefaultUnknownConfidence is the floor confidence when no evidence exists.
	DefaultUnknownConfidence = 0.05

	// QualityStateHealthy indicates fresh measurements consistent with normal uncongested routing.
	QualityStateHealthy = "healthy"
	// QualityStateDegraded indicates acute or sustained latency/retransmission degradation.
	QualityStateDegraded = "degraded"
	// QualityStateRecovering indicates an impaired link showing initial normal observations awaiting confirmation.
	QualityStateRecovering = "recovering"
	// QualityStateStale indicates no recent fresh measurements are available for the node-client slice.
	QualityStateStale = "stale"
)

// ClientProfile describes normalized client network identity and location for quality evaluation.
type ClientProfile struct {
	ClientIP      string
	ASN           uint32
	ASNName       string
	CountryISO    string
	RegionCode    string
	ContinentCode string
	IPFamily      string
	Latitude      *float64
	Longitude     *float64
	GeoAccuracyKm float64
	GeoSource     string
	AnycastStatus string
	FromECS       bool
}

// NodeLinkQuality represents the unified network quality metrics from a candidate edge node to a client network.
type NodeLinkQuality struct {
	NodeID          string     `json:"node_id"`
	EffectiveRTTMs  float64    `json:"effective_rtt_ms"`
	ObservedRTTMs   float64    `json:"observed_rtt_ms,omitempty"`
	PredictedRTTMs  float64    `json:"predicted_rtt_ms,omitempty"`
	RTTP95Ms        float64    `json:"rtt_p95_ms"`
	P95Weight       float64    `json:"p95_weight,omitempty"`
	DispersionMs    float64    `json:"dispersion_ms"`
	LossRate        float64    `json:"loss_rate"`
	Confidence      float64    `json:"confidence"`
	QualityScore    float64    `json:"quality_score"`
	QualityState    string     `json:"quality_state,omitempty"`
	ExplorePriority float64    `json:"explore_priority,omitempty"`
	GeoBaseRTTMs    float64    `json:"geo_base_rtt_ms"`
	GeoBaseKnown    bool       `json:"geo_base_known"`
	SourceTier      string     `json:"source_tier"`
	ProviderDetail  string     `json:"provider_detail,omitempty"`
	AnycastIsolated bool       `json:"anycast_isolated,omitempty"`
	LastObservedAt  *time.Time `json:"last_observed_at,omitempty"`
}

// CompactQualitySnapshot aliases the wire snapshot payload defined in internal/openflare/protocol.
type CompactQualitySnapshot = protocol.CompactQualitySnapshot

// CompactQualityEntry aliases the compact quality entry defined in internal/openflare/protocol.
type CompactQualityEntry = protocol.CompactQualityEntry

// CompactNodePrior aliases per-node baseline geometry defined in internal/openflare/protocol.
type CompactNodePrior = protocol.CompactNodePrior
