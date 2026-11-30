// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package protocol

import "time"

// CompactSnapshotSchemaVersion is the wire schema version for CompactQualitySnapshot.
const CompactSnapshotSchemaVersion = 1

// CompactQualitySnapshot is a versioned, compact snapshot payload distributed to standalone DNS instances.
type CompactQualitySnapshot struct {
	SchemaVersion int                         `json:"schema_version"`
	Generation    uint64                      `json:"generation"`
	GeneratedAt   time.Time                   `json:"generated_at"`
	ProviderName  string                      `json:"provider_name"`
	Entries       []CompactQualityEntry       `json:"entries"`
	NodeDefaults  map[string]CompactNodePrior `json:"node_defaults"`
}

// CompactQualityEntry encodes one measured matrix slice with compact JSON field names.
type CompactQualityEntry struct {
	NodeID          string  `json:"n"`
	ClientASN       uint32  `json:"a"`
	ClientCountry   string  `json:"c"`
	ClientRegion    string  `json:"r,omitempty"`
	IPFamily        string  `json:"f"`
	Level           string  `json:"l"`
	EffectiveRTTMs  float64 `json:"rtt"`
	ObservedRTTMs   float64 `json:"obs_rtt,omitempty"`
	PredictedRTTMs  float64 `json:"pred_rtt,omitempty"`
	RTTP95Ms        float64 `json:"p95"`
	P95Weight       float64 `json:"p95w,omitempty"`
	DispersionMs    float64 `json:"disp,omitempty"`
	LossRate        float64 `json:"loss,omitempty"`
	Confidence      float64 `json:"conf"`
	QualityState    string  `json:"st,omitempty"`
	ExplorePriority float64 `json:"exp,omitempty"`
	GeoBaseRTTMs    float64 `json:"geo_rtt,omitempty"`
	GeoBaseKnown    bool    `json:"geo_ok,omitempty"`
	SourceTier      string  `json:"tier"`
}

// CompactNodePrior carries per-node baseline geometry and median residual for O(1) Rust fallback.
type CompactNodePrior struct {
	NetworkGroup string   `json:"network_group,omitempty"`
	ASN          uint32   `json:"asn,omitempty"`
	Latitude     *float64 `json:"lat,omitempty"`
	Longitude    *float64 `json:"lon,omitempty"`
	MedianExtra  float64  `json:"median_extra,omitempty"`
}
