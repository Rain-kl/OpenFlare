// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/nettools"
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

// NetToolsASNPrefixesResponse aliases nettools.ASNPrefixesResponse for Swagger documentation resolution.
type NetToolsASNPrefixesResponse = nettools.ASNPrefixesResponse

// NetToolsASNUpstreamGraphResponse aliases nettools.ASNUpstreamGraphResponse for Swagger documentation resolution.
type NetToolsASNUpstreamGraphResponse = nettools.ASNUpstreamGraphResponse

// NetToolsASPathResponse aliases nettools.ASPathResponse for Swagger documentation resolution.
type NetToolsASPathResponse = nettools.ASPathResponse

// NetToolsQualityMatrixPage aliases nettools.QualityMatrixPage for Swagger documentation resolution.
type NetToolsQualityMatrixPage = nettools.QualityMatrixPage

// NetToolsQualityPredictResponse aliases nettools.QualityPredictResponse for Swagger documentation resolution.
type NetToolsQualityPredictResponse = nettools.QualityPredictResponse

// NetToolsStatusResponse aliases nettools.NetIntelStatusResponse for Swagger documentation resolution.
type NetToolsStatusResponse = nettools.NetIntelStatusResponse

// NetToolsSyncResponse aliases nettools.TriggerSyncResponse for Swagger documentation resolution.
type NetToolsSyncResponse = nettools.TriggerSyncResponse

// NetToolsProbeTargetPage aliases nettools.ProbeTargetPage for Swagger documentation resolution.
type NetToolsProbeTargetPage = nettools.ProbeTargetPage

// NetToolsProbeTargetRecord aliases networkquality.OpenFlareProbeTarget for Swagger documentation resolution.
type NetToolsProbeTargetRecord = networkquality.OpenFlareProbeTarget

// NetToolsProbeTargetDeleted confirms deletion of a managed active probe target.
type NetToolsProbeTargetDeleted struct {
	TargetID string `json:"target_id"`
	State    string `json:"state"`
}

// NetToolsPingBody defines multi-node active Ping/TCPing/HTTP probe parameters.
type NetToolsPingBody struct {
	// Target IP, hostname, or URL to probe.
	Target string `json:"target" binding:"required" minLength:"1" maxLength:"512"`
	// Probe protocol: icmp, tcp, or http (defaults to icmp).
	Protocol string `json:"protocol,omitempty" enums:"icmp,tcp,http"`
	// Optional target port when protocol is tcp or http (1-65535).
	Port int `json:"port,omitempty" minimum:"1" maximum:"65535"`
	// Number of probes per node (1-10).
	Count int `json:"count,omitempty" minimum:"0" maximum:"10"`
	// Interval between probes in milliseconds (100-2000).
	IntervalMs int `json:"interval_ms,omitempty" minimum:"0" maximum:"2000"`
	// Timeout per probe in milliseconds (500-10000).
	TimeoutMs int `json:"timeout_ms,omitempty" minimum:"0" maximum:"10000"`
	// Optional list of node public IDs; omit to dispatch to all online edge nodes.
	NodeIDs []string `json:"node_ids,omitempty" maxItems:"50"`
}

// NetToolsTracerouteBody defines multi-node active traceroute parameters.
type NetToolsTracerouteBody struct {
	// Target IP or hostname to trace.
	Target string `json:"target" binding:"required" minLength:"1" maxLength:"512"`
	// Probe protocol: icmp, udp, or tcp (defaults to icmp).
	Protocol string `json:"protocol,omitempty" enums:"icmp,udp,tcp"`
	// Optional destination port when protocol is tcp or udp (1-65535).
	Port int `json:"port,omitempty" minimum:"1" maximum:"65535"`
	// Maximum TTL hops (1-40).
	MaxHops int `json:"max_hops,omitempty" minimum:"0" maximum:"40"`
	// Number of probes sent per hop (1-5).
	ProbesPerHop int `json:"probes_per_hop,omitempty" minimum:"0" maximum:"5"`
	// Per-probe timeout in milliseconds (500-5000).
	TimeoutMs int `json:"timeout_ms,omitempty" minimum:"0" maximum:"5000"`
	// Optional list of edge node public IDs.
	NodeIDs []string `json:"node_ids,omitempty" maxItems:"50"`
}

// NetToolsDNSBody configures direct control-plane or multi-node edge DNS probing.
type NetToolsDNSBody struct {
	// Hostname to resolve.
	Domain string `json:"domain" binding:"required" minLength:"1" maxLength:"253"`
	// DNS record type (for example A, AAAA, CNAME, MX, TXT, NS).
	RecordType string `json:"record_type,omitempty" maxLength:"16"`
	// Upstream resolver IP or host:port.
	Resolver string `json:"resolver,omitempty" maxLength:"255"`
	// Optional EDNS0 Client Subnet CIDR (for example 1.2.3.0/24).
	ECSSubnet string `json:"ecs_subnet,omitempty" maxLength:"64"`
	// Timeout in milliseconds.
	TimeoutMs int `json:"timeout_ms,omitempty" minimum:"0" maximum:"15000"`
	// Optional edge node public IDs; omit to query directly from the control plane.
	NodeIDs []string `json:"node_ids,omitempty" maxItems:"50"`
}

// NetToolsComputeProbeBody dispatches a HEAD probe from an Edge node to a Compute executor.
type NetToolsComputeProbeBody struct {
	// Ingress Edge node record ID.
	EdgeID string `json:"edge_id" binding:"required" pattern:"^[1-9][0-9]{0,18}$"`
	// Compute executor node record ID.
	ExecutorID string `json:"executor_id" binding:"required" pattern:"^[1-9][0-9]{0,18}$"`
}

// NetToolsASPathBody compares predicted and observed AS paths from edge nodes toward a target ASN or IP.
type NetToolsASPathBody struct {
	// Target Autonomous System Number (0 when using target_ip).
	TargetASN int `json:"target_asn,omitempty" minimum:"0" maximum:"4294967295"`
	// Optional target IPv4/IPv6 address to resolve ASN/country automatically.
	TargetIP string `json:"target_ip,omitempty" maxLength:"64"`
	// Optional ISO country code fallback.
	TargetCountry string `json:"target_country,omitempty" maxLength:"8"`
	// Optional ISO region/subdivision code.
	TargetRegion string `json:"target_region,omitempty" maxLength:"32"`
	// IP address family: v4, v6, or dual.
	IPFamily string `json:"ip_family,omitempty" enums:"v4,v6,dual"`
	// Optional list of edge node public IDs.
	NodeIDs []string `json:"node_ids,omitempty" maxItems:"50"`
}

// NetToolsNetIntelSyncBody triggers NetIntel database synchronization.
type NetToolsNetIntelSyncBody struct {
	// Force redownload even when remote dataset ETags/metadata have not changed.
	Force bool `json:"force,omitempty"`
}

// NetToolsProbeTargetCreateBody defines a new SSRF-validated active probe target.
type NetToolsProbeTargetCreateBody struct {
	// Target label.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Public IPv4/IPv6 endpoint address.
	IP string `json:"ip" binding:"required" minLength:"1" maxLength:"64"`
	// Probe protocol: icmp or tcp.
	ProbeProto string `json:"probe_proto" binding:"required" enums:"icmp,tcp"`
	// TCP port when probe_proto is tcp (0 for ICMP, 1-65535 for TCP).
	Port int `json:"port,omitempty" minimum:"0" maximum:"65535"`
	// Target ASN metadata.
	ASN int `json:"asn,omitempty" minimum:"0" maximum:"4294967295"`
	// ISO country code.
	Country string `json:"country,omitempty" maxLength:"8"`
	// Region/subdivision code.
	Region string `json:"region,omitempty" maxLength:"64"`
	// Target category (for example carrier, datacenter, public_dns).
	TargetType string `json:"target_type,omitempty" maxLength:"32"`
	// Anycast classification flag.
	AnycastStatus string `json:"anycast_status,omitempty" maxLength:"32"`
	// Enable scheduled active probing for this target (defaults to true).
	Enabled *bool `json:"enabled,omitempty"`
	// Optional administrator notes.
	Notes string `json:"notes,omitempty" maxLength:"500"`
}

// NetToolsProbeTargetUpdateBody partially updates an existing managed active probe target.
type NetToolsProbeTargetUpdateBody struct {
	// Updated display label.
	Name *string `json:"name,omitempty" minLength:"1" maxLength:"128"`
	// Updated probe protocol: icmp or tcp.
	ProbeProto *string `json:"probe_proto,omitempty" enums:"icmp,tcp"`
	// Updated TCP port (0-65535).
	Port *int `json:"port,omitempty" minimum:"0" maximum:"65535"`
	// Updated ASN metadata.
	ASN *int `json:"asn,omitempty" minimum:"0" maximum:"4294967295"`
	// Updated country code.
	Country *string `json:"country,omitempty" maxLength:"8"`
	// Updated region code.
	Region *string `json:"region,omitempty" maxLength:"64"`
	// Updated target category.
	TargetType *string `json:"target_type,omitempty" maxLength:"32"`
	// Updated anycast classification.
	AnycastStatus *string `json:"anycast_status,omitempty" maxLength:"32"`
	// Enable or disable probing on this target.
	Enabled *bool `json:"enabled,omitempty"`
	// Updated notes.
	Notes *string `json:"notes,omitempty" maxLength:"500"`
}

func registerNetToolsBindings(handlers map[string]operationFunc) {
	handlers["openflare_topology_get"] = getTopologySnapshot
	handlers["openflare_nettools_ping"] = dispatchNetToolsPing
	handlers["openflare_nettools_traceroute"] = dispatchNetToolsTraceroute
	handlers["openflare_nettools_dns"] = dispatchNetToolsDNS
	handlers["openflare_nettools_compute_probe"] = dispatchNetToolsComputeProbe
	handlers["openflare_nettools_task_get"] = getNetToolsTask
	handlers["openflare_nettools_traceroute_history"] = listNetToolsTracerouteHistory
	handlers["openflare_nettools_lookup_ip"] = lookupNetToolsIP
	handlers["openflare_nettools_lookup_asn"] = lookupNetToolsASN
	handlers["openflare_nettools_asn_prefixes"] = listNetToolsASNPrefixes
	handlers["openflare_nettools_asn_upstream"] = getNetToolsASNUpstream
	handlers["openflare_nettools_as_path"] = traceNetToolsASPath
	handlers["openflare_nettools_matrix"] = listNetToolsQualityMatrix
	handlers["openflare_nettools_predict"] = predictNetToolsQuality
	handlers["openflare_nettools_netintel_status"] = getNetToolsNetIntelStatus
	handlers["openflare_nettools_netintel_sync"] = syncNetToolsNetIntel
	handlers["openflare_nettools_target_list"] = listNetToolsProbeTargets
	handlers["openflare_nettools_target_create"] = createNetToolsProbeTarget
	handlers["openflare_nettools_target_update"] = updateNetToolsProbeTarget
	handlers["openflare_nettools_target_delete"] = deleteNetToolsProbeTarget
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

func decodePortProbeBody[T any](operationID string, input map[string]string, getPort func(*T) int) (T, *uint16, *operationError) {
	var body T
	if err := decodeBodyFields(operationID, input, &body); err != nil {
		return body, nil, invalidArguments(err)
	}
	port := getPort(&body)
	if port < 0 || port > 65535 {
		return body, nil, invalidArguments(errors.New("port must be between 1 and 65535"))
	}
	if port == 0 {
		return body, nil, nil
	}
	p := uint16(port)
	return body, &p, nil
}

// @ID openflare_nettools_ping
// @Summary Dispatch a multi-node Ping/TCPing/HTTP probe
// @Description Launch a multi-node latency probe task and return its task_id for polling via nettools task-get.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body NetToolsPingBody true "Ping probe parameters"
// @Success 200 {object} OperationResponse{data=NetToolsTaskState}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools ping","scope":"nettools:write","effect":"write"}
// @Router /api/v1/automation/network-tools/ping [post]
func dispatchNetToolsPing(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	body, portPtr, failure := decodePortProbeBody("openflare_nettools_ping", input, func(b *NetToolsPingBody) int { return b.Port })
	if failure != nil {
		return nil, failure
	}
	state, err := nettools.DispatchPing(ctx, nettools.PingDispatchInput{
		Target:     body.Target,
		Protocol:   body.Protocol,
		Port:       portPtr,
		Count:      body.Count,
		IntervalMs: body.IntervalMs,
		TimeoutMs:  body.TimeoutMs,
		NodeIDs:    body.NodeIDs,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "dispatch ping probe", err)
	}
	return state, nil
}

// @ID openflare_nettools_traceroute
// @Summary Dispatch a multi-node traceroute probe
// @Description Launch an active hop-by-hop traceroute probe across selected online edge nodes.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body NetToolsTracerouteBody true "Traceroute parameters"
// @Success 200 {object} OperationResponse{data=NetToolsTaskState}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools traceroute","scope":"nettools:write","effect":"write"}
// @Router /api/v1/automation/network-tools/traceroute [post]
func dispatchNetToolsTraceroute(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	body, portPtr, failure := decodePortProbeBody("openflare_nettools_traceroute", input, func(b *NetToolsTracerouteBody) int { return b.Port })
	if failure != nil {
		return nil, failure
	}
	state, err := nettools.DispatchTraceroute(ctx, nettools.TracerouteDispatchInput{
		Target:       body.Target,
		Protocol:     body.Protocol,
		Port:         portPtr,
		MaxHops:      body.MaxHops,
		ProbesPerHop: body.ProbesPerHop,
		TimeoutMs:    body.TimeoutMs,
		NodeIDs:      body.NodeIDs,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "dispatch traceroute probe", err)
	}
	return state, nil
}

// @ID openflare_nettools_dns
// @Summary Run direct or edge-node DNS lookup with optional ECS
// @Description Resolve DNS records immediately from the control plane or dispatch lookups across edge nodes.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body NetToolsDNSBody true "DNS query parameters"
// @Success 200 {object} OperationResponse{data=NetToolsDNSQueryResponse}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools dns","scope":"nettools:write","effect":"write"}
// @Router /api/v1/automation/network-tools/dns [post]
func dispatchNetToolsDNS(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body NetToolsDNSBody
	if err := decodeBodyFields("openflare_nettools_dns", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	resp, err := nettools.QueryDNS(ctx, nettools.DNSQueryInput{
		Domain:     body.Domain,
		RecordType: body.RecordType,
		Resolver:   body.Resolver,
		ECSSubnet:  body.ECSSubnet,
		TimeoutMs:  body.TimeoutMs,
		NodeIDs:    body.NodeIDs,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "query nettools dns", err)
	}
	return resp, nil
}

// @ID openflare_nettools_compute_probe
// @Summary Probe connectivity from an Edge node to a Compute executor
// @Description Dispatch an authenticated HEAD connectivity check across candidate ingress-to-executor paths.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body NetToolsComputeProbeBody true "Edge and Compute node IDs"
// @Success 200 {object} OperationResponse{data=NetToolsTaskState}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"nettools compute-probe","scope":"nettools:write","effect":"write"}
// @Router /api/v1/automation/network-tools/compute-probe [post]
func dispatchNetToolsComputeProbe(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body NetToolsComputeProbeBody
	if err := decodeBodyFields("openflare_nettools_compute_probe", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	edgeID, err := recordID(map[string]string{"edge_id": body.EdgeID}, "edge_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	executorID, err := recordID(map[string]string{"executor_id": body.ExecutorID}, "executor_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	state, err := nettools.DispatchComputeProbe(ctx, nettools.ComputeProbeInput{
		EdgeID:     edgeID,
		ExecutorID: executorID,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "dispatch compute probe", err)
	}
	return state, nil
}

// @ID openflare_nettools_task_get
// @Summary Poll a network-tools diagnostic task
// @Description Return per-node probe execution results and completion counters for task_id.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param task_id path string true "Diagnostic task ID returned by ping, traceroute, dns, or compute-probe" minlength(1) maxlength(128)
// @Success 200 {object} OperationResponse{data=NetToolsTaskState}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"nettools task-get","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/tasks/{task_id} [get]
func getNetToolsTask(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	taskID := strings.TrimSpace(input["task_id"])
	if taskID == "" {
		return nil, invalidArguments(errors.New("task_id is required"))
	}
	state, err := nettools.GetTask(ctx, taskID)
	if err != nil {
		return nil, resourceFailure(ctx, "get nettools task", err)
	}
	return state, nil
}

// @ID openflare_nettools_traceroute_history
// @Summary List stored traceroute probe history
// @Description Query paginated historical manual and scheduled traceroute records with ASN/hop enrichments.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param page query integer false "Page number (1-based)" minimum(1) default(1)
// @Param page_size query integer false "Page size (1-100)" minimum(1) maximum(100) default(20)
// @Param node_id query string false "Filter by source edge node public identifier" maxlength(128)
// @Param target query string false "Filter by target IP or hostname" maxlength(255)
// @Param trigger_type query string false "Filter by trigger type (manual or scheduled)" maxlength(32)
// @Param target_asn query integer false "Filter by target ASN" minimum(0) maximum(4294967295)
// @Success 200 {object} OperationResponse{data=NetToolsTracerouteHistoryPage}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools traceroute-history","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/traceroute/history [get]
func listNetToolsTracerouteHistory(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	targetASN, err := parseUint32Arg(input["target_asn"], "target_asn", false)
	if err != nil {
		return nil, invalidArguments(err)
	}
	page, pageSize := boundedPageAndSize(input)
	res, err := nettools.ListTracerouteHistory(ctx, nettools.TracerouteHistoryQuery{
		Page:        page,
		PageSize:    pageSize,
		NodeID:      strings.TrimSpace(input["node_id"]),
		Target:      strings.TrimSpace(input["target"]),
		TriggerType: strings.TrimSpace(input["trigger_type"]),
		TargetASN:   targetASN,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "list traceroute history", err)
	}
	return res, nil
}

// @ID openflare_nettools_lookup_ip
// @Summary Lookup IP/hostname Geo, ASN, and BGP neighbors
// @Description Resolve NetIntel GeoIP, ASN metadata, bgp.tools classification tags, and CAIDA/traceroute AS neighbors for an IP or hostname.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param query query string true "Public IPv4/IPv6 address or hostname to inspect" minlength(1) maxlength(255)
// @Success 200 {object} OperationResponse{data=NetToolsIPLookupResponse}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools lookup-ip","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/lookup/ip [get]
func lookupNetToolsIP(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	res, err := nettools.LookupIP(ctx, strings.TrimSpace(input["query"]))
	if err != nil {
		return nil, resourceFailure(ctx, "lookup nettools ip", err)
	}
	return res, nil
}

// @ID openflare_nettools_lookup_asn
// @Summary Lookup ASN metadata and topology neighbors
// @Description Return NetIntel ASN details, tags, and adjacent AS relationships for a 32-bit ASN.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param asn path integer true "Autonomous System Number" minimum(1) maximum(4294967295)
// @Success 200 {object} OperationResponse{data=NetToolsASNDetailResponse}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"nettools lookup-asn","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/lookup/asn/{asn} [get]
func lookupNetToolsASN(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	asn, err := parseUint32Arg(input["asn"], "asn", true)
	if err != nil || asn == 0 {
		return nil, invalidArguments(errors.New("asn must be a positive 32-bit integer"))
	}
	res, err := nettools.LookupASN(ctx, asn)
	if err != nil {
		return nil, resourceFailure(ctx, "lookup nettools asn", err)
	}
	return res, nil
}

// @ID openflare_nettools_asn_prefixes
// @Summary List BGP prefixes announced by an ASN
// @Description Paginate IPv4 or IPv6 BGP prefix announcements associated with an ASN.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param asn path integer true "Autonomous System Number" minimum(1) maximum(4294967295)
// @Param family query string false "IP family filter (v4 or v6)" Enums(v4,v6)
// @Param page query integer false "Page number (1-based)" minimum(1) default(1)
// @Param page_size query integer false "Page size (1-100)" minimum(1) maximum(100) default(20)
// @Success 200 {object} OperationResponse{data=NetToolsASNPrefixesResponse}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools asn-prefixes","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/lookup/asn/{asn}/prefixes [get]
func listNetToolsASNPrefixes(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	asn, err := parseUint32Arg(input["asn"], "asn", true)
	if err != nil || asn == 0 {
		return nil, invalidArguments(errors.New("asn must be a positive 32-bit integer"))
	}
	page, pageSize := boundedPageAndSize(input)
	res, err := nettools.ListASNPrefixes(ctx, asn, strings.TrimSpace(input["family"]), page, pageSize)
	if err != nil {
		return nil, resourceFailure(ctx, "list asn prefixes", err)
	}
	return res, nil
}

// @ID openflare_nettools_asn_upstream
// @Summary Get upstream BGP path graph for an ASN
// @Description Query RIPEstat / NetIntel upstream AS path graph for an origin ASN or prefix.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param asn path integer true "Autonomous System Number" minimum(1) maximum(4294967295)
// @Param prefix query string false "Preferred announced CIDR prefix to sample" maxlength(64)
// @Param refresh query boolean false "Bypass cache and fetch fresh upstream BGP paths"
// @Success 200 {object} OperationResponse{data=NetToolsASNUpstreamGraphResponse}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools asn-upstream","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/lookup/asn/{asn}/upstream-graph [get]
func getNetToolsASNUpstream(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	asn, err := parseUint32Arg(input["asn"], "asn", true)
	if err != nil || asn == 0 {
		return nil, invalidArguments(errors.New("asn must be a positive 32-bit integer"))
	}
	forceRefresh := false
	if raw := strings.TrimSpace(input["refresh"]); raw != "" {
		parsed, parseErr := strconv.ParseBool(raw)
		if parseErr != nil {
			return nil, invalidArguments(errors.New("refresh must be a boolean"))
		}
		forceRefresh = parsed
	}
	res, err := nettools.GetASNUpstreamGraph(ctx, asn, strings.TrimSpace(input["prefix"]), forceRefresh)
	if err != nil {
		return nil, resourceFailure(ctx, "get asn upstream graph", err)
	}
	return res, nil
}

// @ID openflare_nettools_as_path
// @Summary Compare edge node AS paths toward a target ASN or IP
// @Description Compute multi-node AS hop path and predicted quality metrics toward a destination ASN or IP.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body NetToolsASPathBody true "Target ASN/IP and optional candidate node IDs"
// @Success 200 {object} OperationResponse{data=NetToolsASPathResponse}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools as-path","scope":"nettools:write","effect":"write"}
// @Router /api/v1/automation/network-tools/as-path [post]
func traceNetToolsASPath(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body NetToolsASPathBody
	if err := decodeBodyFields("openflare_nettools_as_path", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	targetASN, err := safeUint32(body.TargetASN, "target_asn")
	if err != nil {
		return nil, invalidArguments(err)
	}
	res, err := nettools.TraceASPath(ctx, nettools.ASPathInput{
		TargetASN:     targetASN,
		TargetIP:      body.TargetIP,
		TargetCountry: body.TargetCountry,
		TargetRegion:  body.TargetRegion,
		IPFamily:      body.IPFamily,
		NodeIDs:       body.NodeIDs,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "trace as path", err)
	}
	return res, nil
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
// @Summary Predict edge node quality ranking for a client network
// @Description Simulate SmartDNS quality matrix prediction and latency ranking for a target IP, ASN, or geography.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param target_ip query string false "Client IPv4/IPv6 address" maxlength(64)
// @Param target_asn query integer false "Client ASN" minimum(0) maximum(4294967295)
// @Param target_country query string false "Client ISO country code" maxlength(8)
// @Param target_region query string false "Client region code" maxlength(64)
// @Param ip_family query string false "IP family (v4 or v6)" Enums(v4,v6)
// @Param node_ids query string false "Comma-separated edge node public IDs to score" maxlength(1024)
// @Success 200 {object} OperationResponse{data=NetToolsQualityPredictResponse}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools predict","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/predict [get]
func predictNetToolsQuality(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	targetASN, err := parseUint32Arg(input["target_asn"], "target_asn", false)
	if err != nil {
		return nil, invalidArguments(err)
	}
	res, err := nettools.PredictQualityMatrix(ctx, nettools.QualityPredictInput{
		TargetIP:      strings.TrimSpace(input["target_ip"]),
		TargetASN:     targetASN,
		TargetCountry: strings.TrimSpace(input["target_country"]),
		TargetRegion:  strings.TrimSpace(input["target_region"]),
		IPFamily:      strings.TrimSpace(input["ip_family"]),
		NodeIDs:       splitCommaList(input["node_ids"]),
	})
	if err != nil {
		return nil, resourceFailure(ctx, "predict network quality", err)
	}
	return res, nil
}

// @ID openflare_nettools_netintel_status
// @Summary Get NetIntel dataset status
// @Description Return loaded GeoIP/ASN/CAIDA dataset files, update timestamps, and feature flags.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=NetToolsStatusResponse}
// @Failure 401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools netintel-status","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/netintel/status [get]
func getNetToolsNetIntelStatus(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	res, err := nettools.GetNetIntelStatus(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "get netintel status", err)
	}
	return res, nil
}

// @ID openflare_nettools_netintel_sync
// @Summary Trigger NetIntel dataset synchronization
// @Description Queue or run a NetIntel GeoIP/ASN/CAIDA dataset refresh.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body NetToolsNetIntelSyncBody true "Synchronization options"
// @Success 200 {object} OperationResponse{data=NetToolsSyncResponse}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools netintel-sync","scope":"nettools:write","effect":"write"}
// @Router /api/v1/automation/network-tools/netintel/sync [post]
func syncNetToolsNetIntel(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body NetToolsNetIntelSyncBody
	if err := decodeBodyFields("openflare_nettools_netintel_sync", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	res, err := nettools.TriggerNetIntelSync(ctx, body.Force)
	if err != nil {
		return nil, resourceFailure(ctx, "trigger netintel sync", err)
	}
	return res, nil
}

// @ID openflare_nettools_target_list
// @Summary List managed active probe targets
// @Description Paginate SSRF-validated probe targets used by SmartDNS network quality measurement.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param page query integer false "Page number (1-based)" minimum(1) default(1)
// @Param page_size query integer false "Page size (1-100)" minimum(1) maximum(100) default(20)
// @Param asn query integer false "Filter by ASN" minimum(0) maximum(4294967295)
// @Param country query string false "Filter by ISO country code" maxlength(8)
// @Param ip_family query string false "Filter by IP family (v4 or v6)" Enums(v4,v6)
// @Param target_type query string false "Filter by target type" maxlength(32)
// @Param anycast_status query string false "Filter by anycast status" maxlength(32)
// @Param enabled query boolean false "Filter by enabled status"
// @Param search query string false "Substring search filter" maxlength(128)
// @Success 200 {object} OperationResponse{data=NetToolsProbeTargetPage}
// @Failure 400,401,403,500 {object} OperationResponse
// @x-automation {"cli":"nettools target-list","scope":"nettools:read","effect":"read"}
// @Router /api/v1/automation/network-tools/probe-targets [get]
func listNetToolsProbeTargets(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	asn, err := parseUint32Arg(input["asn"], "asn", false)
	if err != nil {
		return nil, invalidArguments(err)
	}
	var enabledPtr *bool
	if rawEnabled := strings.TrimSpace(input["enabled"]); rawEnabled != "" {
		parsed, parseErr := strconv.ParseBool(rawEnabled)
		if parseErr != nil {
			return nil, invalidArguments(errors.New("enabled must be a boolean"))
		}
		enabledPtr = &parsed
	}
	page, pageSize := boundedPageAndSize(input)
	res, err := nettools.ListProbeTargets(ctx, networkquality.ProbeTargetQuery{
		Page:          page,
		PageSize:      pageSize,
		ASN:           asn,
		Country:       strings.TrimSpace(input["country"]),
		IPFamily:      strings.TrimSpace(input["ip_family"]),
		TargetType:    strings.TrimSpace(input["target_type"]),
		AnycastStatus: strings.TrimSpace(input["anycast_status"]),
		Enabled:       enabledPtr,
		Search:        strings.TrimSpace(input["search"]),
	})
	if err != nil {
		return nil, resourceFailure(ctx, "list probe targets", err)
	}
	return res, nil
}

// @ID openflare_nettools_target_create
// @Summary Create a managed active probe target
// @Description Add an SSRF-validated probe endpoint for SmartDNS network quality monitoring.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body NetToolsProbeTargetCreateBody true "Probe target definition"
// @Success 200 {object} OperationResponse{data=NetToolsProbeTargetRecord}
// @Failure 400,401,403,409,500 {object} OperationResponse
// @x-automation {"cli":"nettools target-create","scope":"nettools:write","effect":"write"}
// @Router /api/v1/automation/network-tools/probe-targets [post]
func createNetToolsProbeTarget(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body NetToolsProbeTargetCreateBody
	if err := decodeBodyFields("openflare_nettools_target_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	asn, err := safeUint32(body.ASN, "asn")
	if err != nil {
		return nil, invalidArguments(err)
	}
	rec, err := nettools.CreateProbeTarget(ctx, nettools.ProbeTargetInput{
		Name:          body.Name,
		IP:            body.IP,
		ProbeProto:    body.ProbeProto,
		Port:          body.Port,
		ASN:           asn,
		Country:       body.Country,
		Region:        body.Region,
		TargetType:    body.TargetType,
		AnycastStatus: body.AnycastStatus,
		Enabled:       body.Enabled,
		Notes:         body.Notes,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "create probe target", err)
	}
	return rec, nil
}

// @ID openflare_nettools_target_update
// @Summary Update a managed active probe target
// @Description Partially update metadata, probe protocol, port, or enabled state of an active probe target.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param target_id path string true "Decimal probe target record ID"
// @Param body body NetToolsProbeTargetUpdateBody true "Updated probe target fields"
// @Success 200 {object} OperationResponse{data=NetToolsProbeTargetRecord}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"nettools target-update","scope":"nettools:write","effect":"write","parameters":{"target_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/network-tools/probe-targets/{target_id} [patch]
func updateNetToolsProbeTarget(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "target_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body NetToolsProbeTargetUpdateBody
	if err := decodeBodyFields("openflare_nettools_target_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	var asnPtr *uint32
	if body.ASN != nil {
		v, err := safeUint32(*body.ASN, "asn")
		if err != nil {
			return nil, invalidArguments(err)
		}
		asnPtr = &v
	}
	rec, err := nettools.UpdateProbeTarget(ctx, id, nettools.ProbeTargetUpdateInput{
		Name:          body.Name,
		ProbeProto:    body.ProbeProto,
		Port:          body.Port,
		ASN:           asnPtr,
		Country:       body.Country,
		Region:        body.Region,
		TargetType:    body.TargetType,
		AnycastStatus: body.AnycastStatus,
		Enabled:       body.Enabled,
		Notes:         body.Notes,
	})
	if err != nil {
		return nil, resourceFailure(ctx, "update probe target", err)
	}
	return rec, nil
}

// @ID openflare_nettools_target_delete
// @Summary Delete a managed active probe target
// @Description Remove a managed probe target and its associated probe results.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param target_id path string true "Decimal probe target record ID"
// @Success 200 {object} OperationResponse{data=NetToolsProbeTargetDeleted}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"nettools target-delete","scope":"nettools:write","effect":"write","parameters":{"target_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/network-tools/probe-targets/{target_id} [delete]
func deleteNetToolsProbeTarget(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "target_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := nettools.DeleteProbeTarget(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete probe target", err)
	}
	return NetToolsProbeTargetDeleted{TargetID: decimalID(id), State: stateDeleted}, nil
}
