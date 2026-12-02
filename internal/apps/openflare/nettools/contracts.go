// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package nettools

import (
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netquality"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

const (
	maxDispatchNodes      = 50
	onlineNodeWindow      = 2 * time.Minute
	maxASPathObservedEdge = 10000
	defaultDNSTimeoutMs   = 4000
	maxDirectDNSAnswers   = 64

	probeProtoICMP = "icmp"
	probeProtoTCP  = "tcp"
	probeProtoUDP  = "udp"
	probeProtoHTTP = "http"

	errNodeWSUnavailable = "edge node WebSocket channel unavailable"
	attributionBGPTools  = "Data powered by bgp.tools"

	defaultPingCount      = 4
	minPingCount          = 1
	maxPingCount          = 10
	defaultPingIntervalMs = 200
	minPingIntervalMs     = 100
	maxPingIntervalMs     = 2000
	defaultPingTimeoutMs  = 3000
	minProbeTimeoutMs     = 500
	maxProbeTimeoutMs     = 10000

	defaultTraceMaxHops   = 30
	minTraceMaxHops       = 1
	maxTraceMaxHops       = 40
	defaultTraceProbes    = 3
	minTraceProbes        = 1
	maxTraceProbes        = 5
	defaultTraceTimeoutMs = 1500
	maxTraceTimeoutMs     = 5000

	maxResolvedHostnameIPs = 4
	ipNeighborsLimit       = 100
	asnNeighborsLimit      = 150
	usPerCentisecond       = 10.0
	centisPerSecond        = 100.0
)

// PingDispatchInput requests a multi-node batch Ping/TCPing/HTTP probe.
type PingDispatchInput struct {
	Target     string   `json:"target"`
	Protocol   string   `json:"protocol"`
	Port       *uint16  `json:"port,omitempty"`
	Count      int      `json:"count"`
	IntervalMs int      `json:"interval_ms"`
	TimeoutMs  int      `json:"timeout_ms"`
	NodeIDs    []string `json:"node_ids,omitempty"`
}

// TracerouteDispatchInput requests a multi-node active traceroute.
type TracerouteDispatchInput struct {
	Target       string   `json:"target"`
	Protocol     string   `json:"protocol"`
	Port         *uint16  `json:"port,omitempty"`
	MaxHops      int      `json:"max_hops"`
	ProbesPerHop int      `json:"probes_per_hop"`
	TimeoutMs    int      `json:"timeout_ms"`
	NodeIDs      []string `json:"node_ids,omitempty"`
}

// TracerouteHistoryQuery filters paginated historical traceroute records.
type TracerouteHistoryQuery struct {
	Page        int
	PageSize    int
	NodeID      string
	Target      string
	TriggerType string
	TargetASN   uint32
}

// TracerouteHistoryItem exposes a decoded historical traceroute record.
type TracerouteHistoryItem struct {
	ID            uint                               `json:"id"`
	TaskID        string                             `json:"task_id"`
	TriggerType   string                             `json:"trigger_type"`
	NodeID        string                             `json:"node_id"`
	Target        string                             `json:"target"`
	ResolvedIP    string                             `json:"resolved_ip"`
	TargetASN     uint32                             `json:"target_asn"`
	TargetCountry string                             `json:"target_country"`
	Protocol      string                             `json:"protocol"`
	HopCount      int                                `json:"hop_count"`
	Reached       bool                               `json:"reached"`
	TotalRTTMs    float64                            `json:"total_rtt_ms"`
	Hops          []netquality.EnrichedTracerouteHop `json:"hops"`
	ASPath        []uint32                           `json:"as_path"`
	ErrorMessage  string                             `json:"error_message,omitempty"`
	CreatedAt     time.Time                          `json:"created_at"`
}

// TracerouteHistoryPage wraps paginated traceroute history records.
type TracerouteHistoryPage struct {
	Total   int64                   `json:"total"`
	Results []TracerouteHistoryItem `json:"results"`
}

// DNSQueryInput configures direct control-plane or multi-node edge DNS probing with optional EDNS0 ECS.
type DNSQueryInput struct {
	Domain     string   `json:"domain"`
	RecordType string   `json:"record_type"`
	Resolver   string   `json:"resolver"`
	ECSSubnet  string   `json:"ecs_subnet,omitempty"`
	TimeoutMs  int      `json:"timeout_ms,omitempty"`
	NodeIDs    []string `json:"node_ids,omitempty"`
}

// EnrichedDNSRecord augments a DNS answer record with GeoIP/ASN intelligence for A/AAAA RRs.
type EnrichedDNSRecord struct {
	protocol.DNSRecord
	CountryISO string   `json:"country_iso,omitempty"`
	CityName   string   `json:"city_name,omitempty"`
	ASN        uint32   `json:"asn,omitempty"`
	ASNName    string   `json:"asn_name,omitempty"`
	ASNTags    []string `json:"asn_tags,omitempty"`
}

// DirectDNSQueryResult carries an immediate control-plane DNS lookup response.
type DirectDNSQueryResult struct {
	Domain        string              `json:"domain"`
	RecordType    string              `json:"record_type"`
	Resolver      string              `json:"resolver"`
	ECSSubnet     string              `json:"ecs_subnet,omitempty"`
	RCode         string              `json:"rcode"`
	Authoritative bool                `json:"authoritative"`
	Truncated     bool                `json:"truncated"`
	UsedTCP       bool                `json:"used_tcp"`
	LatencyMs     float64             `json:"latency_ms"`
	Records       []EnrichedDNSRecord `json:"records"`
}

// DNSQueryResponse returns either an immediate control-plane result or a multi-node polling task.
type DNSQueryResponse struct {
	Mode         string                `json:"mode"` // "direct" or "nodes"
	DirectResult *DirectDNSQueryResult `json:"direct_result,omitempty"`
	Task         *ProbeTaskState       `json:"task,omitempty"`
}

// ASNeighborItem combines CAIDA relationships and observed traceroute hop metrics.
type ASNeighborItem struct {
	PeerASN     uint32   `json:"peer_asn"`
	PeerName    string   `json:"peer_name"`
	PeerCountry string   `json:"peer_country"`
	PeerClass   string   `json:"peer_class"`
	Relation    string   `json:"relation"`
	Tags        []string `json:"tags,omitempty"`
	ObservedRTT float64  `json:"observed_rtt_ms,omitempty"`
	SampleCount int      `json:"sample_count,omitempty"`
}

// IPLookupResponse summarizes IP/hostname geolocation, ASN, bgp.tools tags, and neighbor AS topology.
type IPLookupResponse struct {
	Query       string                        `json:"query"`
	ResolvedIPs []string                      `json:"resolved_ips"`
	Primary     *pkgnetintel.IPLookupResult   `json:"primary,omitempty"`
	AllResults  []*pkgnetintel.IPLookupResult `json:"all_results,omitempty"`
	ASNInfo     *pkgnetintel.ASNInfo          `json:"asn_info,omitempty"`
	Neighbors   []ASNeighborItem              `json:"neighbors"`
	Attribution string                        `json:"attribution"`
}

// ASNDetailResponse summarizes ASN metadata, announced prefixes, and topology neighbors.
type ASNDetailResponse struct {
	ASNInfo     *pkgnetintel.ASNInfo `json:"asn_info"`
	Neighbors   []ASNeighborItem     `json:"neighbors"`
	Attribution string               `json:"attribution"`
}

// ASNPrefixesResponse paginates BGP prefixes announced by an ASN.
type ASNPrefixesResponse struct {
	ASN         uint32                     `json:"asn"`
	Total       int64                      `json:"total"`
	Results     []pkgnetintel.PrefixRecord `json:"results"`
	Attribution string                     `json:"attribution"`
}

// ASPathInput requests multi-node AS path and quality comparison toward a target ASN or IP.
type ASPathInput struct {
	TargetASN     uint32   `json:"target_asn"`
	TargetIP      string   `json:"target_ip"`
	TargetCountry string   `json:"target_country,omitempty"`
	TargetRegion  string   `json:"target_region,omitempty"`
	IPFamily      string   `json:"ip_family,omitempty"`
	NodeIDs       []string `json:"node_ids,omitempty"`
}

// ASPathHopNode identifies one ASN along a predicted or observed AS path.
type ASPathHopNode struct {
	ASN     uint32   `json:"asn"`
	Name    string   `json:"name"`
	Country string   `json:"country"`
	Tags    []string `json:"tags,omitempty"`
}

// NodeASPathComparison scores how each edge node reaches target_asn.
type NodeASPathComparison struct {
	NodeQualityPrediction
	ASHops int             `json:"as_hops"`
	Path   []ASPathHopNode `json:"path"`
}

// ASPathResponse compares edge node paths toward the requested target ASN.
type ASPathResponse struct {
	TargetASN     uint32                 `json:"target_asn"`
	TargetASNInfo *pkgnetintel.ASNInfo   `json:"target_asn_info,omitempty"`
	TargetCountry string                 `json:"target_country,omitempty"`
	TargetRegion  string                 `json:"target_region,omitempty"`
	IPFamily      string                 `json:"ip_family,omitempty"`
	Nodes         []NodeASPathComparison `json:"nodes"`
	Attribution   string                 `json:"attribution"`
}

// QualityPredictInput simulates SmartDNS node ranking and latency prediction for a client network target.
type QualityPredictInput struct {
	TargetIP      string   `json:"target_ip"`
	TargetASN     uint32   `json:"target_asn"`
	TargetCountry string   `json:"target_country"`
	TargetRegion  string   `json:"target_region"`
	IPFamily      string   `json:"ip_family"`
	NodeIDs       []string `json:"node_ids,omitempty"`
}

// NodeQualityPrediction holds predicted latency, confidence, and source breakdown for one edge node.
type NodeQualityPrediction struct {
	NodeID                string     `json:"node_id"`
	NodeName              string     `json:"node_name"`
	NodeIP                string     `json:"node_ip"`
	NodeGeo               string     `json:"node_geo"`
	NodeASN               uint32     `json:"node_asn"`
	NodeASNName           string     `json:"node_asn_name"`
	NetworkGroup          string     `json:"network_group,omitempty"`
	GeoSource             string     `json:"geo_source,omitempty"`
	EffectiveRTTMs        float64    `json:"effective_rtt_ms"`
	RTTP95Ms              float64    `json:"rtt_p95_ms"`
	CandidateDispersionMs float64    `json:"candidate_dispersion_ms"`
	PredictionErrorMs     *float64   `json:"prediction_error_ms,omitempty"`
	QualityScore          float64    `json:"quality_score"`
	Confidence            float64    `json:"confidence"`
	MeasurementSource     string     `json:"measurement_source"`
	PredictionMethod      string     `json:"prediction_method"`
	GeoBaseRTTMs          float64    `json:"geo_base_rtt_ms"`
	GeoBaseKnown          bool       `json:"geo_base_known,omitempty"`
	SampleCount           uint64     `json:"sample_count"`
	DistinctPrefixes      uint32     `json:"distinct_prefixes"`
	LastObservedAt        *time.Time `json:"last_observed_at,omitempty"`
	AnycastIsolated       bool       `json:"anycast_isolated,omitempty"`
	DataSource            string     `json:"data_source"`
}

// QualityPredictResponse ranks all candidate edge nodes for a simulated client query.
type QualityPredictResponse struct {
	TargetIP      string                  `json:"target_ip,omitempty"`
	TargetASN     uint32                  `json:"target_asn"`
	TargetASNInfo *pkgnetintel.ASNInfo    `json:"target_asn_info,omitempty"`
	TargetCountry string                  `json:"target_country,omitempty"`
	TargetRegion  string                  `json:"target_region,omitempty"`
	IPFamily      string                  `json:"ip_family"`
	AnycastStatus string                  `json:"anycast_status,omitempty"`
	GeoSource     string                  `json:"geo_source,omitempty"`
	Nodes         []NodeQualityPrediction `json:"nodes"`
	Attribution   string                  `json:"attribution"`
}

// QualityMatrixItem enriches a matrix row with node metadata.
type QualityMatrixItem struct {
	*model.OpenFlareNetworkQualityMatrix
	NodeName         string `json:"node_name"`
	NodeGeo          string `json:"node_geo"`
	NodeStatus       string `json:"node_status"`
	NodeNetworkGroup string `json:"node_network_group,omitempty"`
	NodeGeoSource    string `json:"node_geo_source,omitempty"`
}

// QualityMatrixPage wraps paginated network quality matrix results.
type QualityMatrixPage struct {
	Total   int64               `json:"total"`
	Results []QualityMatrixItem `json:"results"`
}

// NetIntelStatusResponse reports loaded database statuses and attribution metadata.
type NetIntelStatusResponse struct {
	DataDir      string                          `json:"data_dir"`
	Datasets     []pkgnetintel.DatasetFileStatus `json:"datasets"`
	CAIDAEnabled bool                            `json:"caida_enabled"`
	AutoProbe    bool                            `json:"auto_probe_enabled"`
	Attribution  string                          `json:"attribution"`
}

// TriggerSyncResponse reports either queued async task ID or immediate sync result.
type TriggerSyncResponse struct {
	TaskID  string                `json:"task_id,omitempty"`
	Mode    string                `json:"mode"`
	Summary *netintel.SyncSummary `json:"summary,omitempty"`
}
