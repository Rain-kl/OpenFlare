// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"fmt"
	"net/netip"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"time"

	// Supply IANA zones in server images without a system zoneinfo database.
	_ "time/tzdata"
)

const (
	predicateQType = "qtype"
	minutesPerHour = 60
	minutesPerDay  = 24 * minutesPerHour
)

// FlowPredicate describes one typed condition configured in the visual editor.
type FlowPredicate struct {
	Field    string   `json:"field"`
	Operator string   `json:"operator,omitempty"`
	Values   []string `json:"values,omitempty"`
	Start    string   `json:"start,omitempty"`
	End      string   `json:"end,omitempty"`
	TimeZone string   `json:"time_zone,omitempty"`
} // @name apps_openflare_smartdns.FlowPredicate

var geoCodePattern = regexp.MustCompile(`^[A-Z]{2}(?:-[A-Z0-9]{1,3})?$`)

func compileCaseCondition(branch FlowSwitchCase, request *JDMRequestFields) (string, error) {
	if len(branch.Match) == 0 {
		return strings.TrimSpace(branch.Condition), nil
	}
	if strings.TrimSpace(branch.Condition) != "" {
		return "", fmt.Errorf("choose visual conditions or a JDM expression")
	}
	expressions := make([]string, 0, len(branch.Match))
	for _, predicate := range branch.Match {
		expression, err := compilePredicate(predicate, request)
		if err != nil {
			return "", err
		}
		expressions = append(expressions, expression)
	}
	return strings.Join(expressions, " and "), nil
}

func compilePredicate(predicate FlowPredicate, request *JDMRequestFields) (string, error) {
	switch predicate.Field {
	case "time":
		return compileTimePredicate(predicate, request)
	case "asn_name":
		return compileASNNamePredicate(predicate, request)
	case "ip":
		return compileIPPredicate(predicate.Values, request)
	case "area":
		return compileAreaPredicate(predicate.Values)
	case "country", "continent", "region", "asn", predicateQType:
		return compileListPredicate(predicate)
	default:
		return "", fmt.Errorf("unknown match field %q", predicate.Field)
	}
}

func compileListPredicate(predicate FlowPredicate) (string, error) {
	field := predicate.Field
	if field != predicateQType {
		field = "client." + field
	}
	values := make([]string, 0, len(predicate.Values))
	for _, raw := range predicate.Values {
		value := strings.ToUpper(strings.TrimSpace(raw))
		if value == "" {
			continue
		}
		switch predicate.Field {
		case "asn":
			asn, err := strconv.ParseUint(strings.TrimPrefix(value, "AS"), 10, 32)
			if err != nil || asn == 0 {
				return "", fmt.Errorf("invalid ASN %q", raw)
			}
			values = append(values, strconv.FormatUint(asn, 10))
			continue
		case predicateQType:
			if value != qtypeA && value != qtypeAAAA {
				return "", fmt.Errorf("invalid record type %q", raw)
			}
		case "region":
			if !geoCodePattern.MatchString(value) || !strings.Contains(value, "-") {
				return "", fmt.Errorf("invalid subdivision code %q", raw)
			}
		default:
			if !geoCodePattern.MatchString(value) || strings.Contains(value, "-") {
				return "", fmt.Errorf("invalid geography code %q", raw)
			}
		}
		values = append(values, strconv.Quote(value))
	}
	if len(values) == 0 {
		return "", fmt.Errorf("select a value for %s", predicate.Field)
	}
	return field + " in [" + strings.Join(values, ", ") + "]", nil
}

func compileAreaPredicate(values []string) (string, error) {
	areas := map[string]string{
		"mainland_china": `client.country == "CN"`,
		"hk_mo_tw":       `client.country in ["HK", "MO", "TW"]`,
		"jp_kr":          `client.country in ["JP", "KR"]`,
		"southeast_asia": `client.country in ["BN", "KH", "ID", "LA", "MY", "MM", "PH", "SG", "TH", "TL", "VN"]`,
		"north_america":  `client.continent == "NA"`,
		"europe":         `client.continent == "EU"`,
	}
	var expressions []string
	for _, value := range values {
		expression, ok := areas[value]
		if !ok {
			return "", fmt.Errorf("unknown SmartDNS area %q", value)
		}
		expressions = append(expressions, expression)
	}
	if len(expressions) == 0 {
		return "", fmt.Errorf("select at least one area")
	}
	return "(" + strings.Join(expressions, " or ") + ")", nil
}

func compileASNNamePredicate(predicate FlowPredicate, request *JDMRequestFields) (string, error) {
	if len(predicate.Values) != 1 || strings.TrimSpace(predicate.Values[0]) == "" {
		return "", fmt.Errorf("enter an ASN organization name or pattern")
	}
	value := strings.TrimSpace(predicate.Values[0])
	switch predicate.Operator {
	case "contains":
		index := len(request.Strings)
		request.Strings = append(request.Strings, strings.ToLower(value))
		return fmt.Sprintf("contains(client.asn_name_folded, arguments.s%d)", index), nil
	case "regex":
		pattern, err := syntax.Parse(value, syntax.Perl)
		if err != nil {
			return "", fmt.Errorf("invalid ASN name pattern: %w", err)
		}
		index := len(request.Strings)
		request.Strings = append(request.Strings, pattern.String())
		return fmt.Sprintf(`client.asn_name != "" and matches(client.asn_name, arguments.s%d)`, index), nil
	default:
		return "", fmt.Errorf("unknown ASN name operator %q", predicate.Operator)
	}
}

func compileIPPredicate(values []string, request *JDMRequestFields) (string, error) {
	var expressions []string
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(value)
		if ip, ipErr := netip.ParseAddr(value); ipErr == nil && ip.Zone() == "" {
			ip = ip.Unmap()
			prefix, err = netip.PrefixFrom(ip, ip.BitLen()), nil
		}
		if err != nil || prefix.Addr().Is4In6() {
			return "", fmt.Errorf("invalid IP or CIDR %q", raw)
		}
		if prefix.Addr().Is4() {
			request.IPv4Scope = max(request.IPv4Scope, prefix.Bits())
		} else {
			request.IPv6Scope = max(request.IPv6Scope, prefix.Bits())
		}
		expressions = append(expressions, `startsWith(client.ip_bits, "`+addressBits(prefix.Addr(), prefix.Bits())+`")`)
	}
	if len(expressions) == 0 {
		return "", fmt.Errorf("enter at least one IP or CIDR")
	}
	request.PreciseClient = true
	return "(" + strings.Join(expressions, " or ") + ")", nil
}

func addressBits(ip netip.Addr, bits int) string {
	if !ip.IsValid() {
		return ""
	}
	family := byte('6')
	if ip.Is4() {
		family = '4'
	}
	raw := ip.AsSlice()
	out := make([]byte, 1, bits+1)
	out[0] = family
	for idx := range bits {
		out = append(out, '0'+(raw[idx/8]>>uint(8-1-idx%8))&1)
	}
	return string(out)
}

func compileTimePredicate(predicate FlowPredicate, request *JDMRequestFields) (string, error) {
	start, startOK := clockMinute(predicate.Start)
	end, endOK := clockMinute(predicate.End)
	zone := strings.TrimSpace(predicate.TimeZone)
	if !startOK || !endOK || start == minutesPerDay || start == end || zone == "" || zone == "Local" {
		return "", fmt.Errorf("choose a time zone and a non-empty time window")
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return "", fmt.Errorf("unknown time zone %q", zone)
	}
	index := slices.Index(request.TimeZones, zone)
	if index < 0 {
		index = len(request.TimeZones)
		request.TimeZones = append(request.TimeZones, zone)
	}
	field := fmt.Sprintf("clock.t%d", index)
	if end == 0 || end == minutesPerDay {
		return fmt.Sprintf("%s >= %d", field, start), nil
	}
	join := "and"
	if end < start {
		join = "or"
	}
	return fmt.Sprintf("(%s >= %d %s %s < %d)", field, start, join, field, end), nil
}

func clockMinute(value string) (int, bool) {
	if value == "24:00" {
		return minutesPerDay, true
	}
	clock, err := time.Parse("15:04", value)
	return clock.Hour()*minutesPerHour + clock.Minute(), err == nil && len(value) == 5
}
