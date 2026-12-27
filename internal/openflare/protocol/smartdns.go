// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

import "time"

// SmartDNS wire protocol headers and WebSocket message types.
const (
	SmartDNSContractVersion = 1

	HeaderDNSToken          = "X-DNS-Token"           //nolint:gosec // HTTP header name, not a credential
	HeaderDNSDiscoveryToken = "X-DNS-Discovery-Token" //nolint:gosec // HTTP header name, not a credential

	DNSWSMessageTypeSnapshotChanged  = "dns_snapshot_changed"
	DNSWSMessageTypeDisconnect       = "dns_disconnect"
	DNSWSMessageTypeSimulateRequest  = "dns_simulate_request"
	DNSWSMessageTypeSimulateResponse = "dns_simulate_response"
)

// DNSSimulateRequestPayload asks an online openflare-dns instance to simulate routing over the control WebSocket.
type DNSSimulateRequestPayload struct {
	AtUnix    *uint64            `json:"at_unix,omitempty"`
	RequestID string             `json:"request_id"`
	Domain    string             `json:"domain"`
	QType     string             `json:"qtype"`
	ClientIP  string             `json:"client_ip"`
	PolicyID  *uint              `json:"policy_id,omitempty"`
	HasECS    *bool              `json:"has_ecs,omitempty"`
	Policy    *DNSSnapshotPolicy `json:"policy,omitempty"`
}

// DNSSimulateResponsePayload returns an openflare-dns simulation result or structured error over WebSocket.
type DNSSimulateResponsePayload struct {
	RequestID string             `json:"request_id"`
	Result    *DNSSimulateResult `json:"result,omitempty"`
	Error     string             `json:"error,omitempty"`
	Status    int                `json:"status,omitempty"`
}

// DNSSimulateClient exposes resolved client Geo/ASN metadata reported by openflare-dns during simulation.
type DNSSimulateClient struct {
	ClientIP      string   `json:"client_ip"`
	ClientPrefix  string   `json:"client_prefix"`
	IPFamily      string   `json:"ip_family"`
	ASN           uint32   `json:"asn"`
	ASNName       string   `json:"asn_name,omitempty"`
	CountryISO    string   `json:"country_iso"`
	RegionCode    string   `json:"region_code,omitempty"`
	CityName      string   `json:"city_name,omitempty"`
	Latitude      *float64 `json:"latitude,omitempty"`
	Longitude     *float64 `json:"longitude,omitempty"`
	GeoAccuracyKm float64  `json:"geo_accuracy_km"`
	GeoSource     string   `json:"geo_source"`
	AnycastStatus string   `json:"anycast_status,omitempty"`
}

// DNSSelectedAnswer represents a chosen node IP answer and its score from openflare-dns.
type DNSSelectedAnswer struct {
	NodeID string  `json:"node_id"`
	Name   string  `json:"name"`
	IP     string  `json:"ip"`
	Score  float64 `json:"score"`
} // @name apps_openflare_smartdns.SelectedAnswer

// DNSCandidateTrace captures per-node scoring breakdown returned by openflare-dns during simulation.
type DNSCandidateTrace struct {
	NodeID          string  `json:"node_id"`
	Name            string  `json:"name"`
	IP              string  `json:"ip"`
	Eligible        bool    `json:"eligible"`
	Overloaded      bool    `json:"overloaded"`
	Selected        bool    `json:"selected"`
	ExclusionReason string  `json:"exclusion_reason,omitempty"`
	SourceTier      string  `json:"source_tier,omitempty"`
	EffectiveRTTMs  float64 `json:"effective_rtt_ms"`
	RTTP95Ms        float64 `json:"rtt_p95_ms,omitempty"`
	P95Weight       float64 `json:"p95_weight,omitempty"`
	LossRate        float64 `json:"loss_rate"`
	Confidence      float64 `json:"confidence,omitempty"`
	QualityState    string  `json:"quality_state,omitempty"`
	ExplorePriority float64 `json:"explore_priority,omitempty"`
	LoadIndex       float64 `json:"load_index"`
	LatencyScore    float64 `json:"latency_score"`
	LoadScore       float64 `json:"load_score"`
	GeoScore        float64 `json:"geo_score"`
	TagMultiplier   float64 `json:"tag_multiplier"`
	FinalScore      float64 `json:"final_score"`
} // @name apps_openflare_smartdns.CandidateTrace

// DNSSelectionResult contains the selected DNS answers, matched policy branch, and scoring trace.
type DNSSelectionResult struct {
	RecordType        string              `json:"record_type"`
	CNAMETarget       string              `json:"cname_target,omitempty"`
	RCode             string              `json:"rcode"`
	PolicyID          uint                `json:"policy_id"`
	PolicyName        string              `json:"policy_name"`
	Mode              string              `json:"mode"`
	TTL               int                 `json:"ttl"`
	FallbackUsed      bool                `json:"fallback_used"`
	FallbackReason    string              `json:"fallback_reason,omitempty"`
	HysteresisApplied bool                `json:"hysteresis_applied"`
	ExplorationUsed   bool                `json:"exploration_used"`
	ExploredNodeID    string              `json:"explored_node_id,omitempty"`
	MatchedNodes      []string            `json:"matched_nodes"`
	MatchedConditions []string            `json:"matched_conditions"`
	Answers           []DNSSelectedAnswer `json:"answers"`
	Candidates        []DNSCandidateTrace `json:"candidates"`
} // @name apps_openflare_smartdns.SelectionResult

// DNSSimulateResult combines client context and 4-stage SmartDNS selection trace from openflare-dns.
type DNSSimulateResult struct {
	Domain    string             `json:"domain"`
	QType     string             `json:"qtype"`
	Client    DNSSimulateClient  `json:"client"`
	Selection DNSSelectionResult `json:"selection"`
}

// DNSInstanceRegisterRequest self-registers a standalone openflare-dns instance via discovery token.
type DNSInstanceRegisterRequest struct {
	InstanceID   string   `json:"instance_id,omitempty"`
	Name         string   `json:"name"`
	PublicAddr   string   `json:"public_addr,omitempty"`
	ListenAddr   string   `json:"listen_addr,omitempty"`
	GeoName      string   `json:"geo_name,omitempty"`
	GeoLatitude  *float64 `json:"geo_latitude,omitempty"`
	GeoLongitude *float64 `json:"geo_longitude,omitempty"`
	Version      string   `json:"version,omitempty"`
}

// DNSInstanceRegisterResponse returns assigned instance identity and bearer token after registration.
type DNSInstanceRegisterResponse struct {
	ID          uint   `json:"id"`
	InstanceID  string `json:"instance_id"`
	Name        string `json:"name"`
	AccessToken string `json:"access_token"`
}

// DNSHeartbeatRequest reports periodic throughput, latency percentiles, and system health from a SmartDNS worker.
type DNSHeartbeatRequest struct {
	Version               string            `json:"version,omitempty"`
	PublicAddr            string            `json:"public_addr,omitempty"`
	ListenAddr            string            `json:"listen_addr,omitempty"`
	SnapshotVersion       uint64            `json:"snapshot_version"`
	SnapshotETag          string            `json:"snapshot_etag,omitempty"`
	QPS                   float64           `json:"qps"`
	P50Ms                 float64           `json:"p50_ms"`
	P95Ms                 float64           `json:"p95_ms"`
	P99Ms                 float64           `json:"p99_ms"`
	QueriesTotal          uint64            `json:"queries_total"`
	QueriesSuccess        uint64            `json:"queries_success"`
	QueriesNXDomain       uint64            `json:"queries_nxdomain"`
	QueriesServFail       uint64            `json:"queries_servfail"`
	QueriesRateLimited    uint64            `json:"queries_ratelimited"`
	CacheHitRatio         float64           `json:"cache_hit_ratio"`
	CPUUsagePercent       float64           `json:"cpu_usage_percent"`
	MemoryUsagePercent    float64           `json:"memory_usage_percent"`
	LastError             string            `json:"last_error,omitempty"`
	CapturedAt            *time.Time        `json:"captured_at,omitempty"`
	RemoteUpdateSupported bool              `json:"remote_update_supported,omitempty"`
	UpdateReceipt         *DNSUpdateReceipt `json:"update_receipt,omitempty"`
}

// DNSHeartbeatResponse acknowledges heartbeat ingestion and reports latest control-plane snapshot metadata.
type DNSHeartbeatResponse struct {
	OK              bool              `json:"ok"`
	SnapshotVersion uint64            `json:"snapshot_version"`
	SnapshotETag    string            `json:"snapshot_etag"`
	Update          *DNSUpdateCommand `json:"update,omitempty"`
}

// DNSUpdateCommand identifies a release update a worker should stage.
type DNSUpdateCommand struct {
	ID      string `json:"id"`
	Channel string `json:"channel"`
}

// DNSUpdateReceipt reports the progress of a staged update.
type DNSUpdateReceipt struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// DNSSnapshotEnvelope is the immutable compiled runtime snapshot consumed by Go and Rust SmartDNS data planes.
type DNSSnapshotEnvelope struct {
	Version          uint64                   `json:"version"`
	ETag             string                   `json:"etag"`
	GeneratedAt      time.Time                `json:"generated_at"`
	DelegationDomain string                   `json:"delegation_domain"`
	NSHosts          []string                 `json:"ns_hosts"`
	DefaultTTL       int                      `json:"default_ttl"`
	Nodes            []DNSSnapshotNode        `json:"nodes"`
	Policies         []DNSSnapshotPolicy      `json:"policies"`
	DomainRoutes     []DNSSnapshotDomainRoute `json:"domain_routes"`
	Quality          *CompactQualitySnapshot  `json:"quality"`
}

// DNSSnapshotTag describes a node's resolved tag binding inside the immutable runtime snapshot.
type DNSSnapshotTag struct {
	Slug            string  `json:"slug"`
	Name            string  `json:"name"`
	EffectiveWeight float64 `json:"effective_weight"`
}

// DNSSnapshotNode represents one edge node candidate in the compiled DNS runtime snapshot.
type DNSSnapshotNode struct {
	NodeID                string           `json:"node_id"`
	Name                  string           `json:"name"`
	IPv4Issue             string           `json:"ipv4_issue,omitempty"`
	IPv6Issue             string           `json:"ipv6_issue,omitempty"`
	IPv4                  string           `json:"ipv4"`
	IPv6                  string           `json:"ipv6,omitempty"`
	Status                string           `json:"status"`
	Quarantined           bool             `json:"quarantined"`
	ASN                   uint32           `json:"asn"`
	Country               string           `json:"country,omitempty"`
	GeoLatitude           *float64         `json:"geo_latitude,omitempty"`
	GeoLongitude          *float64         `json:"geo_longitude,omitempty"`
	CapacityBandwidthMbps int              `json:"capacity_bandwidth_mbps"`
	CapacityConnections   int              `json:"capacity_connections"`
	CapacityWeight        int              `json:"capacity_weight"`
	CPUUsagePercent       float64          `json:"cpu_usage_percent"`
	MemoryUsagePercent    float64          `json:"memory_usage_percent"`
	BandwidthMbps         float64          `json:"bandwidth_mbps"`
	ActiveConnections     int64            `json:"active_connections"`
	Tags                  []DNSSnapshotTag `json:"tags"`
}

// DNSSnapshotPolicy contains a compiled SmartDNS policy and its GoRules JDM definition.
type DNSSnapshotPolicy struct {
	ID              uint     `json:"id"`
	Name            string   `json:"name"`
	ScopeType       string   `json:"scope_type"`
	ScopeDomains    []string `json:"scope_domains"`
	StrategyType    string   `json:"strategy_type"`
	Priority        int      `json:"priority"`
	TTL             int      `json:"ttl"`
	MaxAnswers      int      `json:"max_answers"`
	IsDefault       bool     `json:"is_default"`
	FallbackStrat   string   `json:"fallback_strategy"`
	FallbackNodeIDs []string `json:"fallback_node_ids"`
	JDMJSON         string   `json:"jdm_json"`
	Revision        int      `json:"revision"`
}

// DNSSnapshotDomainRoute binds a delegated SmartDNS CNAME target host and its Cloudflare member domains to a policy.
type DNSSnapshotDomainRoute struct {
	TargetHost    string   `json:"target_host"`
	PolicyID      uint     `json:"policy_id"`
	GroupID       uint     `json:"group_id"`
	MemberDomains []string `json:"member_domains"`
}
