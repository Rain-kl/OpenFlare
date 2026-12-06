// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package nettools

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"

	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	pkggeoip "github.com/Rain-kl/OpenFlare/pkg/geoip"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

const (
	attributionRIPEStatOnly = "Data powered by RIPEstat (RIPE NCC)"
	defaultASNPrefixPage    = 1
	defaultASNPrefixSize    = 20
	maxASNPrefixPageSize    = 200
)

type ripeNetworkInfoEnvelope struct {
	Data struct {
		ASNs   []json.RawMessage `json:"asns"`
		Prefix string            `json:"prefix"`
	} `json:"data"`
}

type ripeASOverviewEnvelope struct {
	Data struct {
		Holder    string `json:"holder"`
		Announced bool   `json:"announced"`
	} `json:"data"`
}

type ripeAnnouncedPrefixesEnvelope struct {
	Data struct {
		Prefixes []struct {
			Prefix string `json:"prefix"`
		} `json:"prefixes"`
	} `json:"data"`
}

func parseRIPEASNToken(raw json.RawMessage) uint32 {
	var num uint64
	if err := json.Unmarshal(raw, &num); err == nil && num > 0 && num <= maxValidASN {
		return uint32(num)
	}
	var str string
	if err := json.Unmarshal(raw, &str); err != nil {
		return 0
	}
	cleaned := strings.TrimSpace(strings.ToUpper(str))
	cleaned = strings.TrimPrefix(cleaned, "AS")
	val, err := strconv.ParseUint(cleaned, decimalBase, bitSize32)
	if err != nil || val == 0 || val > maxValidASN {
		return 0
	}
	return uint32(val)
}

func fetchRIPEStatNetworkInfo(ctx context.Context, ip string) (uint32, string, error) {
	endpoint, err := buildRIPEStatURL("/data/network-info/data.json", ip)
	if err != nil {
		return 0, "", err
	}
	body, err := fetchRIPEStatJSON(ctx, endpoint)
	if err != nil {
		return 0, "", err
	}
	var env ripeNetworkInfoEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return 0, "", fmt.Errorf("decode ripestat network-info response: %w", err)
	}
	var primaryASN uint32
	for _, raw := range env.Data.ASNs {
		if parsed := parseRIPEASNToken(raw); parsed > 0 {
			primaryASN = parsed
			break
		}
	}
	return primaryASN, strings.TrimSpace(env.Data.Prefix), nil
}

func fetchRIPEStatASOverview(ctx context.Context, asn uint32) (string, error) {
	endpoint, err := buildRIPEStatURL("/data/as-overview/data.json", fmt.Sprintf("AS%d", asn))
	if err != nil {
		return "", err
	}
	body, err := fetchRIPEStatJSON(ctx, endpoint)
	if err != nil {
		return "", err
	}
	var env ripeASOverviewEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return "", fmt.Errorf("decode ripestat as-overview response: %w", err)
	}
	return strings.TrimSpace(env.Data.Holder), nil
}

func fetchRIPEStatAnnouncedPrefixes(ctx context.Context, asn uint32) ([]pkgnetintel.PrefixRecord, error) {
	endpoint, err := buildRIPEStatURL("/data/announced-prefixes/data.json", fmt.Sprintf("AS%d", asn))
	if err != nil {
		return nil, err
	}
	body, err := fetchRIPEStatJSON(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	var env ripeAnnouncedPrefixesEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode ripestat announced-prefixes response: %w", err)
	}

	seen := make(map[string]struct{}, len(env.Data.Prefixes))
	records := make([]pkgnetintel.PrefixRecord, 0, len(env.Data.Prefixes))
	for _, p := range env.Data.Prefixes {
		parsed, parseErr := netip.ParsePrefix(strings.TrimSpace(p.Prefix))
		if parseErr != nil {
			continue
		}
		norm := parsed.Masked().String()
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		family := pkgnetintel.IPFamilyIPv4
		if parsed.Addr().Unmap().Is6() {
			family = pkgnetintel.IPFamilyIPv6
		}
		records = append(records, pkgnetintel.PrefixRecord{
			CIDR:   norm,
			Family: family,
		})
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Family != records[j].Family {
			return records[i].Family < records[j].Family
		}
		return records[i].CIDR < records[j].CIDR
	})
	return records, nil
}

func appendUniqueDataSource(sources []string, source string) []string {
	for _, existing := range sources {
		if existing == source {
			return sources
		}
	}
	return append(sources, source)
}

func enrichIPGeoFromConfiguredProvider(res *pkgnetintel.IPLookupResult) {
	if res == nil {
		return
	}
	parsedIP := net.ParseIP(res.IP)
	if parsedIP == nil {
		return
	}
	geoInfo, err := ofgeoip.GeoInfoFromIP(parsedIP)
	if err != nil || geoInfo == nil {
		return
	}
	changed := false
	if res.CountryISO == "" && strings.TrimSpace(geoInfo.ISOCode) != "" {
		res.CountryISO = strings.ToUpper(strings.TrimSpace(geoInfo.ISOCode))
		changed = true
	}
	if res.CountryName == "" && strings.TrimSpace(geoInfo.Name) != "" {
		res.CountryName = strings.TrimSpace(geoInfo.Name)
		changed = true
	}
	if res.Latitude == nil && res.Longitude == nil {
		if geoInfo.Latitude != nil && geoInfo.Longitude != nil {
			lat, lon := *geoInfo.Latitude, *geoInfo.Longitude
			res.Latitude = &lat
			res.Longitude = &lon
			res.GeoSource = pkgnetintel.GeoSourceCity
			changed = true
		} else if lat, lon, ok := pkggeoip.CountryCentroidByISO(res.CountryISO); ok {
			res.Latitude = &lat
			res.Longitude = &lon
			res.GeoSource = pkgnetintel.GeoSourceCountry
			changed = true
		}
	}
	if changed {
		res.DataSources = appendUniqueDataSource(res.DataSources, "geoip")
	}
}

func fillRIPEStatASNInfo(ctx context.Context, res *pkgnetintel.IPLookupResult) {
	if res == nil || res.ASN != 0 {
		return
	}
	asn, prefix, err := fetchRIPEStatNetworkInfo(ctx, res.IP)
	if err != nil {
		logger.WarnF(ctx, "[NetTools] RIPEstat network-info fallback for %s failed: %v", res.IP, err)
		return
	}
	if asn == 0 {
		return
	}
	res.ASN = asn
	if res.Prefix == "" && prefix != "" {
		res.Prefix = prefix
	}
	res.DataSources = appendUniqueDataSource(res.DataSources, "ripestat")
	if res.ASNName == "" {
		if holder, holderErr := fetchRIPEStatASOverview(ctx, asn); holderErr == nil && holder != "" {
			res.ASNName = holder
		}
	}
}

func lookupAttributionForResult(primary *pkgnetintel.IPLookupResult) string {
	if primary != nil {
		for _, ds := range primary.DataSources {
			if ds == "bgp.tools" {
				return attributionBGPTools
			}
		}
	}
	return attributionRIPEStatOnly
}

// lookupIPWithFallback resolves IP intelligence via local NetIntel when loaded, falling back on-demand
// to the configured GeoIP provider and RIPEstat APIs when NetIntel is disabled/empty.
func lookupIPWithFallback(ctx context.Context, rawIP string) *pkgnetintel.IPLookupResult {
	res := netintel.LookupIP(rawIP)
	if res == nil {
		return nil
	}
	if res.ASN > 0 && res.CountryISO != "" && res.Latitude != nil && res.Longitude != nil {
		return res
	}
	fillRIPEStatASNInfo(ctx, res)
	if res.CountryISO == "" || res.Latitude == nil || res.Longitude == nil {
		enrichIPGeoFromConfiguredProvider(res)
	}
	return res
}

func lookupASNWithFallback(ctx context.Context, asn uint32) *pkgnetintel.ASNInfo {
	if asn == 0 {
		return nil
	}
	if info := netintel.LookupASN(asn); info != nil {
		return info
	}
	info := &pkgnetintel.ASNInfo{
		ASN:  asn,
		Tags: []string{},
	}
	if holder, err := fetchRIPEStatASOverview(ctx, asn); err != nil {
		logger.WarnF(ctx, "[NetTools] RIPEstat as-overview fallback for AS%d failed: %v", asn, err)
	} else if holder != "" {
		info.Name = holder
	}
	if prefixes, err := fetchRIPEStatAnnouncedPrefixes(ctx, asn); err != nil {
		logger.WarnF(ctx, "[NetTools] RIPEstat announced-prefixes fallback for AS%d failed: %v", asn, err)
	} else {
		for _, p := range prefixes {
			if p.Family == pkgnetintel.IPFamilyIPv6 {
				info.IPv6Prefixes++
			} else {
				info.IPv4Prefixes++
			}
		}
	}
	if info.Name == "" && info.IPv4Prefixes == 0 && info.IPv6Prefixes == 0 {
		return nil
	}
	return info
}

func listASNPrefixesWithFallback(
	ctx context.Context,
	asn uint32,
	family string,
	page, pageSize int,
) ([]pkgnetintel.PrefixRecord, int) {
	if asn == 0 {
		return nil, 0
	}
	if records, total := netintel.ListASNPrefixes(asn, family, page, pageSize); total > 0 {
		return records, total
	}
	if page <= 0 {
		page = defaultASNPrefixPage
	}
	if pageSize <= 0 {
		pageSize = defaultASNPrefixSize
	}
	if pageSize > maxASNPrefixPageSize {
		pageSize = maxASNPrefixPageSize
	}
	fam := strings.ToLower(strings.TrimSpace(family))
	if fam != "" && fam != "all" && fam != pkgnetintel.IPFamilyIPv4 && fam != pkgnetintel.IPFamilyIPv6 {
		return []pkgnetintel.PrefixRecord{}, 0
	}

	all, err := fetchRIPEStatAnnouncedPrefixes(ctx, asn)
	if err != nil {
		logger.WarnF(ctx, "[NetTools] RIPEstat announced-prefixes list for AS%d failed: %v", asn, err)
		return []pkgnetintel.PrefixRecord{}, 0
	}
	filtered := make([]pkgnetintel.PrefixRecord, 0, len(all))
	for _, rec := range all {
		if fam == "" || fam == "all" || rec.Family == fam {
			filtered = append(filtered, rec)
		}
	}
	total := len(filtered)
	start := (page - 1) * pageSize
	if start >= total {
		return []pkgnetintel.PrefixRecord{}, total
	}
	end := min(total, start+pageSize)
	return filtered[start:end], total
}
