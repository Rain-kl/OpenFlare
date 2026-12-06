// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package model

import "time"

// NetworkQualityStatsVersionLegacy identifies legacy summary-only quality samples written to logstore.
const NetworkQualityStatsVersionLegacy = 1

// OpenFlareNetworkQualitySample represents a single aggregated quality observation stored in logstore.
type OpenFlareNetworkQualitySample struct {
	ID                  uint64    `json:"id,string" gorm:"column:id;primaryKey"`
	NodeID              string    `json:"node_id" gorm:"column:node_id;size:64;not null"`
	NodeASN             uint32    `json:"node_asn" gorm:"column:node_asn;not null;default:0"`
	ClientASN           uint32    `json:"client_asn" gorm:"column:client_asn;not null;default:0"`
	ClientCountry       string    `json:"client_country" gorm:"column:client_country;size:16;not null;default:''"`
	ClientRegion        string    `json:"client_region" gorm:"column:client_region;size:32;not null;default:''"`
	IPFamily            string    `json:"ip_family" gorm:"column:ip_family;size:8;not null;default:'unknown'"`
	StatsVersion        int       `json:"stats_version" gorm:"column:stats_version;not null;default:1"`
	Source              string    `json:"source" gorm:"column:source;size:16;not null;default:'tcp_passive'"`
	SampleCount         int       `json:"sample_count" gorm:"column:sample_count;not null;default:0"`
	RTTMinMs            float64   `json:"rtt_min_ms" gorm:"column:rtt_min_ms;not null;default:0"`
	RTTP50Ms            float64   `json:"rtt_p50_ms" gorm:"column:rtt_p50_ms;not null;default:0"`
	RTTP95Ms            float64   `json:"rtt_p95_ms" gorm:"column:rtt_p95_ms;not null;default:0"`
	RTTHist             string    `json:"rtt_hist" gorm:"column:rtt_hist;type:text;not null;default:''"`
	PrefixSketch        string    `json:"prefix_sketch" gorm:"column:prefix_sketch;type:text;not null;default:''"`
	DistinctPrefixCount int       `json:"distinct_prefix_count" gorm:"column:distinct_prefix_count;not null;default:0"`
	ClientLat           *float64  `json:"client_lat,omitempty" gorm:"column:client_lat"`
	ClientLon           *float64  `json:"client_lon,omitempty" gorm:"column:client_lon"`
	GeoAccuracyKm       float64   `json:"geo_accuracy_km" gorm:"column:geo_accuracy_km;not null;default:0"`
	GeoSource           string    `json:"geo_source" gorm:"column:geo_source;size:16;not null;default:''"`
	RetransRate         float64   `json:"retrans_rate" gorm:"column:retrans_rate;not null;default:0"`
	LossRate            float64   `json:"loss_rate" gorm:"column:loss_rate;not null;default:0"`
	HopCount            int       `json:"hop_count" gorm:"column:hop_count;not null;default:0"`
	CapturedAt          time.Time `json:"captured_at" gorm:"column:captured_at"`
	CreatedAt           time.Time `json:"created_at" gorm:"column:created_at"`
}

// TableName returns the GORM table name.
func (OpenFlareNetworkQualitySample) TableName() string {
	return "of_network_quality_samples"
}
