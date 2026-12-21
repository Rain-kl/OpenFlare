// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package performance

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"golang.org/x/net/http/httpguts"
)

const phaseResponse = "response"

// RuleParameters is also the editor schema. Request rules may set any field;
// response rules may only change work that has not yet happened.
//
//nolint:mnd // These numbers are the parameter defaults and bounds.
var RuleParameters = append([]Parameter{
	integer("upstream", "response_header_timeout", 30, 0, 86400),
	integer("upstream", "response_body_timeout", 30, 0, 86400),
	integer("upstream", "downstream_write_timeout", 60, 0, 86400),
	toggle("upstream", "upstream_identity", false),
	toggle("cache", "cache_bypass", false),
	toggle("cache", "cache_no_store", false),
	toggle("upstream", "flush_immediately", false),
}, SiteParameters...)

// ResponseParameters lists settings that may still be overridden in the response phase.
var ResponseParameters = func() []Parameter {
	var fields []Parameter
	for _, p := range RuleParameters {
		switch p.Key {
		case "response_body_timeout", "downstream_write_timeout", "cache_no_store", "flush_immediately", "gzip_enabled", "gzip_level", "gzip_min_length":
			fields = append(fields, p)
		}
	}
	return fields
}()

type rule struct {
	Phase    string         `json:"phase"`
	Match    map[string]any `json:"match"`
	Settings Settings       `json:"settings"`
}

func normalizeRule(raw map[string]json.RawMessage) (rule, error) {
	var r rule
	var input, conditions map[string]json.RawMessage
	if len(raw) != 3 || json.Unmarshal(raw["phase"], &r.Phase) != nil ||
		json.Unmarshal(raw["match"], &conditions) != nil || len(conditions) == 0 ||
		json.Unmarshal(raw["settings"], &input) != nil || len(input) == 0 {
		return r, fmt.Errorf("expected phase, non-empty match and settings")
	}
	fields := RuleParameters
	switch r.Phase {
	case "request":
	case phaseResponse:
		fields = ResponseParameters
	default:
		return r, fmt.Errorf("invalid phase")
	}
	r.Match = make(map[string]any, len(conditions))
	for key, value := range conditions {
		normalized, err := normalizeRuleCondition(r.Phase, key, value)
		if err != nil {
			return r, err
		}
		r.Match[key] = normalized
	}
	if (r.Match["header_name"] == nil) != (r.Match["header_value"] == nil) || (r.Match["path"] != nil && r.Match["path_prefix"] != nil) {
		return r, fmt.Errorf("expected a header name/value pair and at most one path condition")
	}
	var err error
	r.Settings, err = normalize(input, fields, false)
	return r, err
}

func normalizeRuleCondition(phase, key string, value json.RawMessage) (any, error) {
	if key == "status" && phase == phaseResponse {
		var status int
		if json.Unmarshal(value, &status) != nil || status < 200 || status > 599 {
			return nil, fmt.Errorf("invalid status")
		}
		return status, nil
	}
	var s string
	if json.Unmarshal(value, &s) != nil || strings.TrimSpace(s) == "" || len(s) > 1024 || !httpguts.ValidHeaderFieldValue(s) {
		return nil, fmt.Errorf("invalid condition %q", key)
	}
	normalized, valid := validateRuleStringCondition(phase, key, s)
	if !valid {
		return nil, fmt.Errorf("invalid %s condition %q", phase, key)
	}
	return normalized, nil
}

func validateRuleStringCondition(phase, key, s string) (string, bool) {
	switch key {
	case "path", "path_prefix":
		return s, strings.HasPrefix(s, "/") && !strings.ContainsAny(s, "?# \t")
	case "method":
		return s, httpguts.ValidHeaderFieldName(s) && s == strings.ToUpper(s)
	case "header_name":
		return s, httpguts.ValidHeaderFieldName(s)
	case "header_value":
		return s, true
	case "content_type":
		major, minor, _ := strings.Cut(s, "/")
		valid := phase == phaseResponse && httpguts.ValidHeaderFieldName(major) && httpguts.ValidHeaderFieldName(minor) &&
			!strings.Contains(major, "*") && (minor == "*" || !strings.Contains(minor, "*"))
		return strings.ToLower(s), valid
	default:
		return "", false
	}
}

// NormalizeSite validates sparse base fields and ordered conditional overrides.
func NormalizeSite(input map[string]json.RawMessage) (Settings, error) {
	raw, ok := input["rules"]
	if !ok {
		return normalize(input, SiteParameters, false)
	}
	base := maps.Clone(input)
	delete(base, "rules")
	settings, err := normalize(base, SiteParameters, false)
	if err != nil {
		return nil, err
	}
	var entries []map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil || entries == nil || len(entries) > 32 {
		return nil, fmt.Errorf("expected an array of at most 32 rules")
	}
	rules := make([]rule, len(entries))
	for i, entry := range entries {
		rules[i], err = normalizeRule(entry)
		if err != nil {
			return nil, fmt.Errorf("rules[%d]: %w", i, err)
		}
	}
	if len(rules) > 0 {
		settings["rules"] = rules
	}
	return settings, nil
}
