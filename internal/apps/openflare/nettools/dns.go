// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package nettools

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/google/uuid"
	"github.com/miekg/dns"
)

// QueryDNS executes either a direct control-plane DNS lookup (with EDNS0 ECS) or dispatches across edge nodes.
func QueryDNS(ctx context.Context, input DNSQueryInput) (*DNSQueryResponse, error) {
	domain := strings.TrimSpace(strings.TrimSuffix(input.Domain, "."))
	if domain == "" {
		return nil, newValidationError(errDomainRequired)
	}
	if !isValidHostnameSyntax(domain) {
		return nil, newValidationError(errTargetInvalid)
	}

	qtype, err := ValidateDNSRecordType(input.RecordType)
	if err != nil {
		return nil, err
	}
	resolver, err := ValidateResolver(ctx, input.Resolver, false)
	if err != nil {
		return nil, err
	}
	ecsSubnet, err := ValidateECSSubnet(input.ECSSubnet)
	if err != nil {
		return nil, err
	}
	timeoutMsInt := clampInt(input.TimeoutMs, defaultDNSTimeoutMs, minProbeTimeoutMs, maxProbeTimeoutMs)
	timeoutMs := uint64(timeoutMsInt) //nolint:gosec // clamped positive 500..10000

	if len(input.NodeIDs) == 0 {
		direct, err := executeDirectDNSQuery(ctx, domain, qtype, resolver, ecsSubnet, time.Duration(timeoutMsInt)*time.Millisecond)
		if err != nil {
			return nil, err
		}
		return &DNSQueryResponse{
			Mode:         "direct",
			DirectResult: direct,
		}, nil
	}

	nodes, err := selectDispatchNodes(ctx, input.NodeIDs)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	taskID := "dns-" + uuid.NewString()
	state := &ProbeTaskState{
		TaskID:     taskID,
		Kind:       "dns_query",
		Target:     domain,
		CreatedAt:  now,
		ExpiresAt:  now.Add(taskTTL),
		TotalNodes: len(nodes),
		Status:     TaskStatusRunning,
		Nodes:      make([]*ProbeNodeResult, 0, len(nodes)),
	}
	for _, n := range nodes {
		res := &ProbeNodeResult{
			NodeID:   n.NodeID,
			NodeName: n.Name,
			NodeGeo:  n.GeoName,
			NodeASN:  n.ASN,
			Status:   NodeResultStatusPending,
		}
		dispatch := protocol.NetProbeTaskDispatch{
			ProbeID: taskID,
			Kind:    "dns_query",
			DNS: &protocol.DNSQueryRequest{
				Domain:     domain,
				RecordType: qtype,
				Resolver:   resolver,
				ECSSubnet:  ecsSubnet,
				TimeoutMs:  &timeoutMs,
			},
		}
		if !websocket.DispatchNetProbeTask(ctx, n.NodeID, dispatch) {
			res.Status = NodeResultStatusOffline
			res.Error = errNodeWSUnavailable
		}
		state.Nodes = append(state.Nodes, res)
	}
	saveTaskState(ctx, state)
	return &DNSQueryResponse{
		Mode: "nodes",
		Task: state,
	}, nil
}

func executeDirectDNSQuery(
	ctx context.Context,
	domain, qtype, resolver, ecsSubnet string,
	timeout time.Duration,
) (*DirectDNSQueryResult, error) {
	rrType, ok := dns.StringToType[qtype]
	if !ok {
		return nil, newValidationError(errDNSRecordTypeInvalid)
	}

	msg := new(dns.Msg)
	msg.SetQuestion(dns.Fqdn(domain), rrType)
	msg.RecursionDesired = true

	if ecsSubnet != "" {
		prefix, err := netip.ParsePrefix(ecsSubnet)
		if err != nil {
			return nil, newValidationError(errECSSubnetInvalid)
		}
		addr := prefix.Masked().Addr()
		opt := &dns.OPT{
			Hdr: dns.RR_Header{
				Name:   ".",
				Rrtype: dns.TypeOPT,
				Class:  dns.DefaultMsgSize,
			},
		}
		subnet := &dns.EDNS0_SUBNET{
			Code:        dns.EDNS0SUBNET,
			SourceScope: 0,
			Address:     net.ParseIP(addr.String()),
		}
		if addr.Is4() {
			subnet.Family = 1
			subnet.SourceNetmask = uint8(prefix.Bits()) //nolint:gosec // validated 8..32
		} else {
			subnet.Family = 2
			subnet.SourceNetmask = uint8(prefix.Bits()) //nolint:gosec // validated 24..128
		}
		opt.Option = append(opt.Option, subnet)
		msg.Extra = append(msg.Extra, opt)
	}

	usedTCP := false
	client := &dns.Client{Net: "udp", Timeout: timeout}
	resp, rtt, err := client.ExchangeContext(ctx, msg, resolver)
	if err == nil && resp != nil && resp.Truncated {
		usedTCP = true
		tcpClient := &dns.Client{Net: "tcp", Timeout: timeout}
		tcpResp, tcpRTT, tcpErr := tcpClient.ExchangeContext(ctx, msg, resolver)
		if tcpErr == nil && tcpResp != nil {
			resp = tcpResp
			rtt = tcpRTT
		}
	}
	if err != nil {
		return nil, fmt.Errorf("DNS query failed: %w", err)
	}

	records := make([]EnrichedDNSRecord, 0, min(len(resp.Answer), maxDirectDNSAnswers))
	for _, rr := range resp.Answer {
		if len(records) >= maxDirectDNSAnswers {
			break
		}
		hdr := rr.Header()
		rtype := dns.TypeToString[hdr.Rrtype]
		val := formatDNSRecordValue(rr)
		entry := EnrichedDNSRecord{
			DNSRecord: protocol.DNSRecord{
				Name:       strings.TrimSuffix(hdr.Name, "."),
				RecordType: rtype,
				TTL:        hdr.Ttl,
				Value:      val,
			},
		}
		if rtype == "A" || rtype == "AAAA" {
			enrichDirectDNSRecord(&entry, val)
		}
		records = append(records, entry)
	}

	rcodeStr := dns.RcodeToString[resp.Rcode]
	if rcodeStr == "" {
		rcodeStr = strconv.Itoa(resp.Rcode)
	}
	return &DirectDNSQueryResult{
		Domain:        domain,
		RecordType:    qtype,
		Resolver:      resolver,
		ECSSubnet:     ecsSubnet,
		RCode:         rcodeStr,
		Authoritative: resp.Authoritative,
		Truncated:     resp.Truncated,
		UsedTCP:       usedTCP,
		LatencyMs:     math.Round(float64(rtt.Microseconds())/usPerCentisecond) / centisPerSecond,
		Records:       records,
	}, nil
}

func enrichDirectDNSRecord(entry *EnrichedDNSRecord, rawIP string) {
	if entry == nil {
		return
	}
	if info := netintel.LookupIP(rawIP); info != nil && (info.ASN > 0 || info.CountryISO != "") {
		entry.CountryISO = info.CountryISO
		entry.CityName = info.CityName
		entry.ASN = info.ASN
		entry.ASNName = info.ASNName
		entry.ASNTags = info.ASNTags
		return
	}
	if parsed := net.ParseIP(rawIP); parsed != nil {
		if geoInfo, err := ofgeoip.GeoInfoFromIP(parsed); err == nil && geoInfo != nil {
			entry.CountryISO = strings.ToUpper(strings.TrimSpace(geoInfo.ISOCode))
		}
	}
}

func formatDNSRecordValue(rr dns.RR) string {
	switch v := rr.(type) {
	case *dns.A:
		return v.A.String()
	case *dns.AAAA:
		return v.AAAA.String()
	case *dns.CNAME:
		return strings.TrimSuffix(v.Target, ".")
	case *dns.NS:
		return strings.TrimSuffix(v.Ns, ".")
	case *dns.PTR:
		return strings.TrimSuffix(v.Ptr, ".")
	case *dns.MX:
		return fmt.Sprintf("%d %s", v.Preference, strings.TrimSuffix(v.Mx, "."))
	case *dns.TXT:
		return strings.Join(v.Txt, " ")
	default:
		full := rr.String()
		hdr := rr.Header().String()
		return strings.TrimSpace(strings.TrimPrefix(full, hdr))
	}
}

func resolveLookupTargetIPs(ctx context.Context, query string) ([]string, error) {
	if addr, err := netip.ParseAddr(query); err == nil {
		return []string{addr.Unmap().String()}, nil
	}
	if prefix, err := netip.ParsePrefix(query); err == nil {
		return []string{prefix.Addr().Unmap().String()}, nil
	}
	_, host, vErr := ValidateProbeTarget(ctx, query, true, false)
	if vErr != nil {
		return nil, vErr
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return []string{addr.Unmap().String()}, nil
	}
	resolveCtx, cancel := context.WithTimeout(ctx, hostResolveTimeout)
	defer cancel()
	addrs, rErr := net.DefaultResolver.LookupNetIP(resolveCtx, "ip", host)
	if rErr != nil || len(addrs) == 0 {
		return nil, newValidationError(errHostnameNoPublicIP)
	}
	ips := make([]string, 0, min(len(addrs), maxResolvedHostnameIPs))
	for _, a := range addrs {
		unmapped := a.Unmap()
		if !isBlockedAddr(unmapped) {
			ips = append(ips, unmapped.String())
		}
		if len(ips) >= maxResolvedHostnameIPs {
			break
		}
	}
	if len(ips) == 0 {
		return nil, newValidationError(errTargetPrivateBlocked)
	}
	return ips, nil
}
