// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/nettools"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/option"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/topology"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"
)

const (
	defaultNetToolsPage     = 1
	defaultNetToolsPageSize = 20
	maxNetToolsPageSize     = 100
)

// TopologySnapshot aliases topology.Snapshot for Swagger documentation resolution.
type TopologySnapshot = topology.Snapshot

// NetToolsTaskState aliases nettools.ProbeTaskState for Swagger documentation resolution.
type NetToolsTaskState = nettools.ProbeTaskState

// NetToolsTracerouteHistoryPage aliases nettools.TracerouteHistoryPage for Swagger documentation resolution.
type NetToolsTracerouteHistoryPage = nettools.TracerouteHistoryPage

// NetToolsDNSQueryResponse aliases nettools.DNSQueryResponse for Swagger documentation resolution.
type NetToolsDNSQueryResponse = nettools.DNSQueryResponse

// NetToolsIPLookupResponse aliases nettools.IPLookupResponse for Swagger documentation resolution.
type NetToolsIPLookupResponse = nettools.IPLookupResponse

// NetToolsASNDetailResponse aliases nettools.ASNDetailResponse for Swagger documentation resolution.
type NetToolsASNDetailResponse = nettools.ASNDetailResponse

// NetToolsASPathResponse aliases nettools.ASPathResponse for Swagger documentation resolution.
type NetToolsASPathResponse = nettools.ASPathResponse

// NetToolsQualityMatrixPage aliases nettools.QualityMatrixPage for Swagger documentation resolution.
type NetToolsQualityMatrixPage = nettools.QualityMatrixPage

// NetToolsQualityPredictResponse aliases nettools.QualityPredictResponse for Swagger documentation resolution.
type NetToolsQualityPredictResponse = nettools.QualityPredictResponse

// GeoIPLookupResult aliases option.GeoIPLookupView for Swagger documentation resolution.
type GeoIPLookupResult = option.GeoIPLookupView

// NetToolsLookupOutput wraps IP, ASN, or GeoIP lookup responses.
type NetToolsLookupOutput struct {
	Kind  string                     `json:"kind"`
	IP    *NetToolsIPLookupResponse  `json:"ip,omitempty"`
	ASN   *NetToolsASNDetailResponse `json:"asn,omitempty"`
	GeoIP *GeoIPLookupResult         `json:"geoip,omitempty"`
}

// NetToolsProbeBody configures an on-demand ping, traceroute, or DNS probe.
type NetToolsProbeBody struct {
	// Probe method: ping, traceroute, or dns.
	Method string `json:"method" binding:"required" enums:"ping,traceroute,dns"`
	// Target IP, hostname, or URL (ping/traceroute) or domain name (dns).
	Target string `json:"target" binding:"required" minLength:"1" maxLength:"512"`
	// Protocol (icmp/tcp/http for ping; icmp/udp/tcp for traceroute) or DNS record type (A, AAAA, CNAME, MX, TXT, NS) for dns.
	Protocol string `json:"protocol,omitempty" maxLength:"16"`
	// Optional TCP/UDP/HTTP destination port (1-65535).
	Port int `json:"port,omitempty" minimum:"0" maximum:"65535"`
	// Number of ping probes per node (1-10).
	Count int `json:"count,omitempty" minimum:"0" maximum:"10"`
	// Interval between ping probes in milliseconds (100-2000).
	IntervalMs int `json:"interval_ms,omitempty" minimum:"0" maximum:"2000"`
	// Maximum traceroute TTL hops (1-40).
	MaxHops int `json:"max_hops,omitempty" minimum:"0" maximum:"40"`
	// Traceroute probes per hop (1-5).
	ProbesPerHop int `json:"probes_per_hop,omitempty" minimum:"0" maximum:"5"`
	// Probe or DNS query timeout in milliseconds (1-15000).
	TimeoutMs int `json:"timeout_ms,omitempty" minimum:"0" maximum:"15000"`
	// Upstream DNS resolver IP or host:port (when method is dns).
	Resolver string `json:"resolver,omitempty" maxLength:"255"`
	// Optional EDNS0 Client Subnet CIDR (for example 1.2.3.0/24, when method is dns).
	ECSSubnet string `json:"ecs_subnet,omitempty" maxLength:"64"`
	// Optional edge node public IDs; omit for all online edge nodes (or control-plane direct for dns).
	NodeIDs []string `json:"node_ids,omitempty" maxItems:"50"`
}

// NetToolsProbeOutput returns async task state for ping/traceroute or synchronous DNS resolution output.
type NetToolsProbeOutput struct {
	Method string                    `json:"method"`
	Task   *NetToolsTaskState        `json:"task,omitempty"`
	DNS    *NetToolsDNSQueryResponse `json:"dns,omitempty"`
}

// NetToolsProbeResultOutput wraps one async probe task or paginated traceroute history.
type NetToolsProbeResultOutput struct {
	Task    *NetToolsTaskState             `json:"task,omitempty"`
	History *NetToolsTracerouteHistoryPage `json:"history,omitempty"`
}

// NetToolsPredictOutput wraps network quality prediction and optional predicted/observed AS path comparison.
type NetToolsPredictOutput struct {
	Prediction *NetToolsQualityPredictResponse `json:"prediction"`
	ASPath     *NetToolsASPathResponse         `json:"as_path,omitempty"`
}

func registerNetToolsBindings(handlers map[string]operationFunc) {
	handlers["openflare_topology_get"] = getTopologySnapshot
	handlers["openflare_nettools_lookup"] = lookupNetTools
	handlers["openflare_nettools_probe"] = dispatchNetToolsProbe
	handlers["openflare_nettools_probe_result"] = readNetToolsProbeResult
	handlers["openflare_nettools_matrix"] = listNetToolsQualityMatrix
	handlers["openflare_nettools_predict"] = predictNetToolsQuality
}

func parseUint32Arg(raw, name string, required bool) (uint32, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if required {
			return 0, errors.New(name + " is required")
		}
		return 0, nil
	}
	parsed, err := strconv.ParseUint(trimmed, 10, 32)
	if err != nil {
		return 0, errors.New(name + " must be an unsigned 32-bit integer")
	}
	return uint32(parsed), nil
}

func splitCommaList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func boundedPageAndSize(input map[string]string) (int, int) {
	page := inputInt(input, "page")
	if page <= 0 {
		page = defaultNetToolsPage
	}
	pageSize := inputInt(input, "page_size")
	if pageSize <= 0 {
		pageSize = defaultNetToolsPageSize
	}
	if pageSize > maxNetToolsPageSize {
		pageSize = maxNetToolsPageSize
	}
	return page, pageSize
}

// @ID openflare_topology_get
// @Summary Get observed network topology snapshot
// @Description Return point-in-time topology nodes (edge, compute, connector) and observed/probed link latencies without credentials.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=TopologySnapshot}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"topology get","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/topology [get]
func getTopologySnapshot(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	snap, err := topology.Read(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "read topology", err)
	}
	return snap, nil
}

// @ID openflare_nettools_lookup
// @Summary Lookup IP, ASN, or GeoIP intelligence
// @Description Resolve GeoIP/ASN/BGP neighbors for an IP or hostname (kind=ip), 32-bit ASN details and neighbors (kind=asn), or explicit GeoIP database/provider lookup (kind=geoip).
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param kind query string false "Lookup mode: ip, asn, or geoip" Enums(ip,asn,geoip) default(ip)
// @Param query query string false "IPv4/IPv6 address or hostname (required for kind=ip or kind=geoip)" maxlength(255)
// @Param asn query integer false "32-bit Autonomous System Number (required for kind=asn)" minimum(1) maximum(4294967295)
// @Param provider query string false "Optional GeoIP provider override when kind=geoip (for example geolite2, ip2region, netintel)" maxlength(32)
// @Success 200 {object} OperationResponse{data=NetToolsLookupOutput}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"nettools lookup","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/lookup [get]
func lookupNetTools(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	kind := strings.TrimSpace(input["kind"])
	if kind == "" {
		kind = "ip"
	}
	switch kind {
	case "ip":
		query := strings.TrimSpace(input["query"])
		if query == "" {
			return nil, invalidArguments(errors.New("query is required when kind is ip"))
		}
		res, err := nettools.LookupIP(ctx, query)
		if err != nil {
			return nil, resourceFailure(ctx, "lookup nettools ip", err)
		}
		return NetToolsLookupOutput{Kind: "ip", IP: res}, nil
	case "asn":
		asn, err := parseUint32Arg(input["asn"], "asn", true)
		if err != nil || asn == 0 {
			return nil, invalidArguments(errors.New("asn must be a positive 32-bit integer when kind is asn"))
		}
		res, err := nettools.LookupASN(ctx, asn)
		if err != nil {
			return nil, resourceFailure(ctx, "lookup nettools asn", err)
		}
		return NetToolsLookupOutput{Kind: "asn", ASN: res}, nil
	case "geoip":
		query := strings.TrimSpace(input["query"])
		if query == "" {
			return nil, invalidArguments(errors.New("query is required when kind is geoip"))
		}
		res, err := option.LookupGeoIP(ctx, strings.TrimSpace(input["provider"]), query)
		if err != nil {
			return nil, resourceFailure(ctx, "lookup geoip", err)
		}
		return NetToolsLookupOutput{Kind: "geoip", GeoIP: res}, nil
	default:
		return nil, invalidArguments(errors.New("kind must be one of ip, asn, or geoip"))
	}
}

func optionalProbePort(port int) (*uint16, error) {
	if port < 0 || port > 65535 {
		return nil, errors.New("port must be between 1 and 65535")
	}
	if port == 0 {
		return nil, nil
	}
	p := uint16(port)
	return &p, nil
}

// @ID openflare_nettools_probe
// @Summary Dispatch a multi-node Ping, Traceroute, or DNS probe
// @Description Launch a multi-node latency probe (method=ping) or hop-by-hop trace (method=traceroute) returning a task_id for openflare_nettools_probe_result, or run an immediate direct/edge DNS lookup (method=dns).
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body NetToolsProbeBody true "Network probe parameters"
// @Success 200 {object} OperationResponse{data=NetToolsProbeOutput}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools probe","scope":"nettools:write","effect":"write"}
// @Router /api/v1/automation/network-tools/probe [post]
func dispatchNetToolsProbe(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body NetToolsProbeBody
	if err := decodeBodyFields("openflare_nettools_probe", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	portPtr, err := optionalProbePort(body.Port)
	if err != nil {
		return nil, invalidArguments(err)
	}
	method := strings.TrimSpace(body.Method)
	switch method {
	case "ping":
		state, err := nettools.DispatchPing(ctx, nettools.PingDispatchInput{
			Target: body.Target, Protocol: body.Protocol, Port: portPtr,
			Count: body.Count, IntervalMs: body.IntervalMs, TimeoutMs: body.TimeoutMs, NodeIDs: body.NodeIDs,
		})
		if err != nil {
			return nil, resourceFailure(ctx, "dispatch ping probe", err)
		}
		return NetToolsProbeOutput{Method: method, Task: state}, nil
	case "traceroute":
		state, err := nettools.DispatchTraceroute(ctx, nettools.TracerouteDispatchInput{
			Target: body.Target, Protocol: body.Protocol, Port: portPtr,
			MaxHops: body.MaxHops, ProbesPerHop: body.ProbesPerHop, TimeoutMs: body.TimeoutMs, NodeIDs: body.NodeIDs,
		})
		if err != nil {
			return nil, resourceFailure(ctx, "dispatch traceroute probe", err)
		}
		return NetToolsProbeOutput{Method: method, Task: state}, nil
	case "dns":
		resp, err := nettools.QueryDNS(ctx, nettools.DNSQueryInput{
			Domain: body.Target, RecordType: body.Protocol, Resolver: body.Resolver,
			ECSSubnet: body.ECSSubnet, TimeoutMs: body.TimeoutMs, NodeIDs: body.NodeIDs,
		})
		if err != nil {
			return nil, resourceFailure(ctx, "query nettools dns", err)
		}
		return NetToolsProbeOutput{Method: method, DNS: resp}, nil
	default:
		return nil, invalidArguments(errors.New("method must be ping, traceroute, or dns"))
	}
}

// @ID openflare_nettools_probe_result
// @Summary Read probe task status or list traceroute history
// @Description Supply task_id to poll an asynchronous ping/traceroute task started by openflare_nettools_probe, or omit task_id to query paginated historical traceroute records.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param task_id query string false "Probe task identifier from openflare_nettools_probe" maxlength(64)
// @Param page query integer false "Page number (1-based) when listing history" minimum(1) default(1)
// @Param page_size query integer false "Page size (1-100) when listing history" minimum(1) maximum(100) default(20)
// @Param node_id query string false "Filter history by source edge node public identifier" maxlength(128)
// @Param target query string false "Filter history by target IP or hostname" maxlength(255)
// @Param trigger_type query string false "Filter history by trigger type (manual or scheduled)" maxlength(32)
// @Param target_asn query integer false "Filter history by target ASN" minimum(0) maximum(4294967295)
// @Success 200 {object} OperationResponse{data=NetToolsProbeResultOutput}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"nettools probe-result","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/probes [get]
func readNetToolsProbeResult(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	if taskID := strings.TrimSpace(input["task_id"]); taskID != "" {
		state, err := nettools.GetTask(ctx, taskID)
		if err != nil {
			return nil, resourceFailure(ctx, "get nettools task", err)
		}
		return NetToolsProbeResultOutput{Task: state}, nil
	}
	targetASN, err := parseUint32Arg(input["target_asn"], "target_asn", false)
	if err != nil {
		return nil, invalidArguments(err)
	}
	page, pageSize := boundedPageAndSize(input)
	res, err := nettools.ListTracerouteHistory(ctx, nettools.TracerouteHistoryQuery{
		Page: page, PageSize: pageSize, NodeID: strings.TrimSpace(input["node_id"]),
		Target: strings.TrimSpace(input["target"]), TriggerType: strings.TrimSpace(input["trigger_type"]), TargetASN: targetASN,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "list traceroute history", err)
	}
	return NetToolsProbeResultOutput{History: res}, nil
}

// @ID openflare_nettools_matrix
// @Summary Query measured network quality matrix
// @Description List measured/aggregated SmartDNS network quality matrix entries filtered by node, ASN, geo, or data source.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param page query integer false "Page number (1-based)" minimum(1) default(1)
// @Param page_size query integer false "Page size (1-100)" minimum(1) maximum(100) default(20)
// @Param node_id query string false "Filter by edge node public ID" maxlength(128)
// @Param client_asn query integer false "Filter by client ASN" minimum(0) maximum(4294967295)
// @Param client_country query string false "Filter by ISO country code" maxlength(8)
// @Param client_region query string false "Filter by region code" maxlength(64)
// @Param ip_family query string false "Filter by IP family (v4 or v6)" Enums(v4,v6)
// @Param aggregation_level query string false "Filter by aggregation level" maxlength(32)
// @Param measurement_source query string false "Filter by measurement source" maxlength(32)
// @Param data_source query string false "Filter by data source" maxlength(32)
// @Param search query string false "Substring search filter" maxlength(128)
// @Param sort_by query string false "Sort column" maxlength(64)
// @Success 200 {object} OperationResponse{data=NetToolsQualityMatrixPage}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools matrix","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/matrix [get]
func listNetToolsQualityMatrix(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	clientASN, err := parseUint32Arg(input["client_asn"], "client_asn", false)
	if err != nil {
		return nil, invalidArguments(err)
	}
	page, pageSize := boundedPageAndSize(input)
	res, err := nettools.ListQualityMatrix(ctx, networkquality.MatrixQuery{
		Page:              page,
		PageSize:          pageSize,
		NodeID:            strings.TrimSpace(input["node_id"]),
		ClientASN:         clientASN,
		ClientCountry:     strings.TrimSpace(input["client_country"]),
		ClientRegion:      strings.TrimSpace(input["client_region"]),
		IPFamily:          strings.TrimSpace(input["ip_family"]),
		AggregationLevel:  strings.TrimSpace(input["aggregation_level"]),
		MeasurementSource: strings.TrimSpace(input["measurement_source"]),
		DataSource:        strings.TrimSpace(input["data_source"]),
		Search:            strings.TrimSpace(input["search"]),
		SortBy:            strings.TrimSpace(input["sort_by"]),
	})
	if err != nil {
		return nil, resourceFailure(ctx, "list network quality matrix", err)
	}
	return res, nil
}

// @ID openflare_nettools_predict
// @Summary Predict edge node quality ranking and optional AS path trace
// @Description Simulate SmartDNS quality matrix prediction and latency ranking for a target IP, ASN, or geography; set include_as_path=true (with target_ip or target_asn) to also include predicted vs observed BGP AS paths.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param target_ip query string false "Client IPv4/IPv6 address" maxlength(64)
// @Param target_asn query integer false "Client ASN" minimum(0) maximum(4294967295)
// @Param target_country query string false "Client ISO country code" maxlength(8)
// @Param target_region query string false "Client region code" maxlength(64)
// @Param ip_family query string false "IP family (v4 or v6)" Enums(v4,v6)
// @Param node_ids query string false "Comma-separated edge node public IDs to score" maxlength(1024)
// @Param include_as_path query boolean false "Include predicted vs observed AS path comparisons (requires target_ip or target_asn)" default(false)
// @Success 200 {object} OperationResponse{data=NetToolsPredictOutput}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools predict","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/predict [get]
func predictNetToolsQuality(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	targetASN, err := parseUint32Arg(input["target_asn"], "target_asn", false)
	if err != nil {
		return nil, invalidArguments(err)
	}
	nodeIDs := splitCommaList(input["node_ids"])
	pred, err := nettools.PredictQualityMatrix(ctx, nettools.QualityPredictInput{
		TargetIP:      strings.TrimSpace(input["target_ip"]),
		TargetASN:     targetASN,
		TargetCountry: strings.TrimSpace(input["target_country"]),
		TargetRegion:  strings.TrimSpace(input["target_region"]),
		IPFamily:      strings.TrimSpace(input["ip_family"]),
		NodeIDs:       nodeIDs,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "predict network quality", err)
	}
	out := NetToolsPredictOutput{Prediction: pred}
	if input["include_as_path"] == boolTrueString {
		asPath, err := nettools.TraceASPath(ctx, nettools.ASPathInput{
			TargetASN: targetASN, TargetIP: strings.TrimSpace(input["target_ip"]),
			TargetCountry: strings.TrimSpace(input["target_country"]), TargetRegion: strings.TrimSpace(input["target_region"]),
			IPFamily: strings.TrimSpace(input["ip_family"]), NodeIDs: nodeIDs,
		})
		if err != nil {
			return nil, resourceFailure(ctx, "trace as path", err)
		}
		out.ASPath = asPath
	}
	return out, nil
}
