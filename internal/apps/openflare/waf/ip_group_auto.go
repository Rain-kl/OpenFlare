// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	exprlang "github.com/expr-lang/expr"
)

const (
	defaultWAFIPGroupAutoLookback    = "1h"
	defaultWAFIPGroupAutoLookbackDur = time.Hour
	maxWAFIPGroupAutoLookback        = 30 * 24 * time.Hour
)

// IPGroupAutoTestInput tests automatic IP group configuration.
type IPGroupAutoTestInput struct {
	AutoConfig json.RawMessage `json:"auto_config"`
}

// IPGroupAutoTestResult is the response for automatic IP group test.
type IPGroupAutoTestResult struct {
	MatchedIPs   []string `json:"matched_ips"`
	MatchedCount int      `json:"matched_count"`
	Lookback     string   `json:"lookback"`
	RuleCount    int      `json:"rule_count"`
	TestedAt     string   `json:"tested_at"`
}

type ipGroupAutoConfig struct {
	Lookback string            `json:"lookback"`
	TTL      int               `json:"ttl"`
	Rules    []ipGroupAutoRule `json:"rules"`
	// lookbackDuration is resolved from Lookback (and legacy lookback_minutes) for runtime queries.
	lookbackDuration time.Duration `json:"-"`
}

type ipGroupAutoRule struct {
	Name string `json:"name"`
	Expr string `json:"expr"`
}

// TestIPGroupAutoConfig evaluates automatic IP group rules against recent access logs.
func TestIPGroupAutoConfig(ctx context.Context, input IPGroupAutoTestInput) (*IPGroupAutoTestResult, error) {
	config, err := parseIPGroupAutoConfig(input.AutoConfig)
	if err != nil {
		return nil, &RuleValidationError{Err: err}
	}
	now := time.Now().UTC()
	ips, err := evaluateParsedIPGroupAutoConfig(ctx, config, now)
	if err != nil {
		return nil, err
	}
	return &IPGroupAutoTestResult{
		MatchedIPs:   ips,
		MatchedCount: len(ips),
		Lookback:     config.Lookback,
		RuleCount:    len(config.Rules),
		TestedAt:     now.Format(time.RFC3339),
	}, nil
}

func normalizeIPGroupAutoConfig(raw json.RawMessage) (string, error) {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		text = "{}"
	}
	config, err := parseIPGroupAutoConfig(json.RawMessage(text))
	if err != nil {
		return "", err
	}
	normalized, err := json.Marshal(config)
	if err != nil {
		return "", err
	}
	return string(normalized), nil
}

func parseIPGroupAutoConfig(raw json.RawMessage) (ipGroupAutoConfig, error) {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		text = "{}"
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(text), &object); err != nil || object == nil {
		return ipGroupAutoConfig{}, errors.New("automatic IP group configuration must be a JSON object")
	}
	var config ipGroupAutoConfig
	if err := json.Unmarshal([]byte(text), &config); err != nil {
		return ipGroupAutoConfig{}, errors.New("automatic IP group configuration must be a JSON object")
	}
	lookbackDur, lookbackText, err := resolveIPGroupAutoLookback(object)
	if err != nil {
		return ipGroupAutoConfig{}, err
	}
	config.Lookback = lookbackText
	config.lookbackDuration = lookbackDur
	if config.TTL == 0 {
		config.TTL = -1
	}
	if config.Rules == nil {
		config.Rules = []ipGroupAutoRule{}
	}
	for i, rule := range config.Rules {
		rule.Name = strings.TrimSpace(rule.Name)
		rule.Expr = strings.TrimSpace(rule.Expr)
		if rule.Expr == "" {
			return ipGroupAutoConfig{}, fmt.Errorf("expression in automatic rule %d must not be empty", i+1)
		}
		if _, err := exprlang.Compile(rule.Expr, exprlang.Env(ipGroupAutoRuleEnv{}), exprlang.AsBool()); err != nil {
			return ipGroupAutoConfig{}, fmt.Errorf("invalid expression in automatic rule %s: %w", displayIPGroupAutoRuleName(rule, i), err)
		}
		config.Rules[i] = rule
	}
	return config, nil
}

// resolveIPGroupAutoLookback accepts lookback as duration string (60m/1h) or legacy lookback_minutes number.
func resolveIPGroupAutoLookback(object map[string]any) (time.Duration, string, error) {
	if raw, ok := object["lookback"]; ok && raw != nil {
		dur, text, err := parseIPGroupLookbackValue(raw)
		if err != nil {
			return 0, "", err
		}
		return dur, text, nil
	}
	if raw, ok := object["lookback_minutes"]; ok && raw != nil {
		// legacy: minutes as number or numeric string
		minutes, err := parsePositiveNumber(raw)
		if err != nil {
			return 0, "", fmt.Errorf("invalid lookback_minutes: %w", err)
		}
		if minutes <= 0 {
			return defaultWAFIPGroupAutoLookbackDur, defaultWAFIPGroupAutoLookback, nil
		}
		dur := time.Duration(minutes) * time.Minute
		if dur > maxWAFIPGroupAutoLookback {
			return 0, "", fmt.Errorf("lookback window must not exceed %s", formatLookbackDuration(maxWAFIPGroupAutoLookback))
		}
		return dur, formatLookbackDuration(dur), nil
	}
	return defaultWAFIPGroupAutoLookbackDur, defaultWAFIPGroupAutoLookback, nil
}

func parseIPGroupLookbackValue(raw any) (time.Duration, string, error) {
	switch v := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return defaultWAFIPGroupAutoLookbackDur, defaultWAFIPGroupAutoLookback, nil
		}
		// bare integer string → minutes
		if isAllDigits(trimmed) {
			minutes, err := parsePositiveNumber(trimmed)
			if err != nil || minutes <= 0 {
				return 0, "", errors.New("invalid lookback format; use a duration such as 60m or 1h")
			}
			dur := time.Duration(minutes) * time.Minute
			if dur > maxWAFIPGroupAutoLookback {
				return 0, "", fmt.Errorf("lookback window must not exceed %s", formatLookbackDuration(maxWAFIPGroupAutoLookback))
			}
			return dur, formatLookbackDuration(dur), nil
		}
		dur, err := time.ParseDuration(strings.ToLower(trimmed))
		if err != nil || dur <= 0 {
			return 0, "", errors.New("invalid lookback format; use a duration such as 60m or 1h")
		}
		if dur > maxWAFIPGroupAutoLookback {
			return 0, "", fmt.Errorf("lookback window must not exceed %s", formatLookbackDuration(maxWAFIPGroupAutoLookback))
		}
		return dur, formatLookbackDuration(dur), nil
	case float64:
		if v <= 0 {
			return defaultWAFIPGroupAutoLookbackDur, defaultWAFIPGroupAutoLookback, nil
		}
		if v != float64(int64(v)) {
			return 0, "", errors.New("lookback must be a whole number of minutes")
		}
		dur := time.Duration(int64(v)) * time.Minute
		if dur > maxWAFIPGroupAutoLookback {
			return 0, "", fmt.Errorf("lookback window must not exceed %s", formatLookbackDuration(maxWAFIPGroupAutoLookback))
		}
		return dur, formatLookbackDuration(dur), nil
	case json.Number:
		return parseIPGroupLookbackValue(string(v))
	default:
		return 0, "", errors.New("invalid lookback format; use a duration such as 60m or 1h")
	}
}

func parsePositiveNumber(raw any) (int, error) {
	switch v := raw.(type) {
	case float64:
		if v != float64(int(v)) {
			return 0, errors.New("must be an integer")
		}
		return int(v), nil
	case int:
		return v, nil
	case int64:
		return int(v), nil
	case json.Number:
		i, err := v.Int64()
		if err != nil {
			return 0, err
		}
		return int(i), nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" || !isAllDigits(trimmed) {
			return 0, errors.New("must be an integer")
		}
		n := 0
		for _, ch := range trimmed {
			n = n*10 + int(ch-'0')
		}
		return n, nil
	default:
		return 0, errors.New("must be an integer")
	}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func formatLookbackDuration(d time.Duration) string {
	if d <= 0 {
		return defaultWAFIPGroupAutoLookback
	}
	// Prefer compact human units used in config examples.
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	return d.String()
}
