// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package smartdns

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"

	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/qualityapi"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	pkggeoip "github.com/Rain-kl/OpenFlare/pkg/geoip"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

const (
	qtypeA            = "A"
	qtypeAAAA         = "AAAA"
	ecsIPv4PrefixBits = 24
	ecsIPv6PrefixBits = 48
	ipv4TotalBits     = 32
	ipv6TotalBits     = 128
)

// SimulateInput requests an offline/debug SmartDNS routing simulation for a client IP and domain.
type SimulateInput struct {
	Domain   string `json:"domain"`
	QType    string `json:"qtype"` // "A" or "AAAA"
	ClientIP string `json:"client_ip"`
	PolicyID *uint  `json:"policy_id,omitempty"`
	HasECS   *bool  `json:"has_ecs,omitempty"`
}

// SimulatorClientContext exposes resolved client Geo/ASN metadata used during simulation.
type SimulatorClientContext struct {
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

// SimulateResult combines client context and 4-stage SmartDNS selection trace.
type SimulateResult struct {
	Domain    string                 `json:"domain"`
	QType     string                 `json:"qtype"`
	Client    SimulatorClientContext `json:"client"`
	Selection SelectionResult        `json:"selection"`
}

// SimulateResolution runs JDM evaluation, qualityapi lookup, and 4-stage scoring without sending UDP packets.
func SimulateResolution(ctx context.Context, input SimulateInput) (*SimulateResult, error) {
	domain := normalizeDomain(input.Domain)
	if domain == "" {
		return nil, newLogicError(http.StatusBadRequest, errSimulatorDomainInvalid)
	}
	parsedIP := net.ParseIP(strings.TrimSpace(input.ClientIP))
	if parsedIP == nil {
		return nil, newLogicError(http.StatusBadRequest, errSimulatorIPInvalid)
	}
	qtype := strings.ToUpper(strings.TrimSpace(input.QType))
	if qtype == "" {
		qtype = qtypeA
	}
	if qtype != qtypeA && qtype != qtypeAAAA {
		return nil, newLogicError(http.StatusBadRequest, errSimulatorQTypeInvalid)
	}

	bundle, err := DefaultSnapshotManager().EnsureCurrent(ctx)
	if err != nil {
		return nil, err
	}

	matchedPolicy, err := resolveSimulatorPolicy(ctx, bundle, input.PolicyID, domain)
	if err != nil {
		return nil, err
	}

	clientProfile, clientCtx := buildClientProfileFromIP(parsedIP, familyForQType(qtype))
	clientProfile.FromECS = input.HasECS != nil && *input.HasECS
	nodeIDs := make([]string, 0, len(bundle.Envelope.Nodes))
	for _, n := range bundle.Envelope.Nodes {
		nodeIDs = append(nodeIDs, n.NodeID)
	}
	qualities := qualityapi.Default().EvaluateNodes(ctx, nodeIDs, clientProfile)

	selection := SelectNodes(SelectInput{
		Domain:    domain,
		QType:     qtype,
		ClientKey: clientCtx.ClientPrefix,
		Client:    clientProfile,
		Nodes:     bundle.Envelope.Nodes,
		Policy:    matchedPolicy,
		Quality:   qualities,
		Now:       time.Now().UTC(),
	})
	if selection.Err != nil {
		return nil, selection.Err
	}

	return &SimulateResult{
		Domain:    domain,
		QType:     qtype,
		Client:    clientCtx,
		Selection: selection,
	}, nil
}

func buildClientProfileFromIP(ip net.IP, answerFamily string) (qualityapi.ClientProfile, SimulatorClientContext) {
	ipStr := ip.String()
	prefix := normalizeClientPrefix(ip)
	lookup := netintel.LookupIP(ipStr)

	profile := qualityapi.ClientProfile{
		ClientIP: ipStr,
		IPFamily: answerFamily,
	}
	if profile.IPFamily == "" {
		profile.IPFamily = pkgnetintel.DetectIPFamily(ipStr)
	}
	simClient := SimulatorClientContext{
		ClientIP:     ipStr,
		ClientPrefix: prefix,
		IPFamily:     profile.IPFamily,
	}
	if lookup != nil {
		profile.ASN = lookup.ASN
		profile.ASNName = lookup.ASNName
		profile.CountryISO = lookup.CountryISO
		profile.RegionCode = lookup.RegionCode
		profile.ContinentCode = lookup.ContinentCode
		profile.Latitude = lookup.Latitude
		profile.Longitude = lookup.Longitude
		profile.GeoAccuracyKm = lookup.AccuracyRadiusKm
		profile.GeoSource = lookup.GeoSource
		profile.AnycastStatus = lookup.AnycastStatus

		simClient.ASN = lookup.ASN
		simClient.ASNName = lookup.ASNName
		simClient.CountryISO = lookup.CountryISO
		simClient.RegionCode = lookup.RegionCode
		simClient.CityName = lookup.CityName
		simClient.Latitude = lookup.Latitude
		simClient.Longitude = lookup.Longitude
		simClient.GeoAccuracyKm = lookup.AccuracyRadiusKm
		simClient.GeoSource = lookup.GeoSource
		simClient.AnycastStatus = lookup.AnycastStatus
	}
	fillClientGeoFallback(ip, &profile, &simClient)
	return profile, simClient
}

func fillClientGeoFallback(ip net.IP, profile *qualityapi.ClientProfile, simClient *SimulatorClientContext) {
	if ip == nil || profile == nil {
		return
	}
	if profile.CountryISO == "" || profile.Latitude == nil || profile.Longitude == nil {
		applyGeoInfoFallback(ip, profile)
	}
	if (profile.Latitude == nil || profile.Longitude == nil) && profile.CountryISO != "" {
		if lat, lon, ok := pkggeoip.CountryCentroidByISO(profile.CountryISO); ok {
			profile.Latitude = &lat
			profile.Longitude = &lon
			profile.GeoSource = pkgnetintel.GeoSourceCountry
		}
	}
	syncSimClientGeo(profile, simClient)
}

func applyGeoInfoFallback(ip net.IP, profile *qualityapi.ClientProfile) {
	info, err := ofgeoip.GeoInfoFromIP(ip)
	if err != nil || info == nil {
		return
	}
	if profile.CountryISO == "" && strings.TrimSpace(info.ISOCode) != "" {
		profile.CountryISO = strings.ToUpper(strings.TrimSpace(info.ISOCode))
	}
	if (profile.Latitude == nil || profile.Longitude == nil) && info.Latitude != nil && info.Longitude != nil {
		lat, lon := *info.Latitude, *info.Longitude
		profile.Latitude = &lat
		profile.Longitude = &lon
		profile.GeoSource = pkgnetintel.GeoSourceCity
	}
}

func syncSimClientGeo(profile *qualityapi.ClientProfile, simClient *SimulatorClientContext) {
	if simClient == nil {
		return
	}
	if simClient.CountryISO == "" && profile.CountryISO != "" {
		simClient.CountryISO = profile.CountryISO
	}
	if simClient.Latitude == nil && profile.Latitude != nil {
		lat := *profile.Latitude
		simClient.Latitude = &lat
	}
	if simClient.Longitude == nil && profile.Longitude != nil {
		lon := *profile.Longitude
		simClient.Longitude = &lon
	}
	if (simClient.GeoSource == "" || simClient.GeoSource == pkgnetintel.GeoSourceUnknown) && profile.GeoSource != "" {
		simClient.GeoSource = profile.GeoSource
	}
}

func resolveSimulatorPolicy(
	ctx context.Context,
	bundle *CompiledSnapshotBundle,
	policyID *uint,
	domain string,
) (protocol.DNSSnapshotPolicy, error) {
	if policyID != nil && *policyID > 0 {
		for _, p := range bundle.Envelope.Policies {
			if p.ID == *policyID {
				return p, nil
			}
		}
		// Allow simulating disabled policies stored in DB too.
		pv, err := GetPolicy(ctx, *policyID)
		if err != nil {
			return protocol.DNSSnapshotPolicy{}, err
		}
		return policyViewToSnapshotPolicy(pv), nil
	}
	p, ok := matchPolicyForDomain(&bundle.Envelope, domain)
	if !ok {
		return protocol.DNSSnapshotPolicy{}, newLogicError(http.StatusNotFound, errPolicyNotFound)
	}
	return p, nil
}

func normalizeClientPrefix(ip net.IP) string {
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		masked := v4.Mask(net.CIDRMask(ecsIPv4PrefixBits, ipv4TotalBits))
		return masked.String() + "/24"
	}
	if v6 := ip.To16(); v6 != nil {
		masked := v6.Mask(net.CIDRMask(ecsIPv6PrefixBits, ipv6TotalBits))
		return masked.String() + "/48"
	}
	return ip.String()
}

func policyViewToSnapshotPolicy(pv *PolicyView) protocol.DNSSnapshotPolicy {
	if pv == nil {
		return protocol.DNSSnapshotPolicy{}
	}
	return protocol.DNSSnapshotPolicy{
		ID:              pv.ID,
		Name:            pv.Name,
		ScopeType:       pv.ScopeType,
		ScopeDomains:    pv.ScopeDomains,
		StrategyType:    pv.StrategyType,
		Priority:        pv.Priority,
		TTL:             pv.TTL,
		MaxAnswers:      pv.MaxAnswers,
		IsDefault:       pv.IsDefault,
		FallbackStrat:   pv.FallbackStrategy,
		FallbackNodeIDs: pv.FallbackNodeIDs,
		JDMJSON:         pv.JDMJSON,
		Revision:        pv.Revision,
	}
}
