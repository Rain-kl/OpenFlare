// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/integration/artifactfetch"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/geoip/iputil"
	"github.com/Rain-kl/OpenFlare/pkg/logger"

	exprlang "github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"gorm.io/gorm"
)

const (
	ipGroupSyncSuccess             = "success"
	maxWAFIPGroupSubscriptionBytes = 2 * 1024 * 1024
	ipGroupSubscriptionTimeout     = 15 * time.Second
)

type ipGroupAutoRuleEnv struct {
	IP               string  `expr:"ip"`
	RequestCount     int     `expr:"request_count"`
	Status404Count   int     `expr:"status_404_count"`
	Status404Ratio   float64 `expr:"status_404_ratio"`
	IPHostCount      int     `expr:"ip_host_count"`
	IPHostRatio      float64 `expr:"ip_host_ratio"`
	ClientErrorCount int     `expr:"client_error_count"`
	ServerErrorCount int     `expr:"server_error_count"`
	LastSeenUnix     int64   `expr:"last_seen_unix"`
	statusCounts     map[int]int
}

func (env ipGroupAutoRuleEnv) StatusCount(code any) int {
	if env.statusCounts == nil {
		return 0
	}
	return countStatusMatches(env.statusCounts, code)
}

func (env ipGroupAutoRuleEnv) StatusRatio(code any) float64 {
	if env.RequestCount <= 0 || env.statusCounts == nil {
		return 0.0
	}
	return float64(countStatusMatches(env.statusCounts, code)) / float64(env.RequestCount)
}

const maxHTTPStatusCodeDigits = 999

// countStatusMatches sums status counts for an exact code or class token.
// Accepted forms:
//   - int / int64 / float64: exact status code (e.g. 404)
//   - string digits: exact status code (e.g. "404")
//   - string class: "1xx".."5xx" (case-insensitive), matching that hundred range
func countStatusMatches(statusCounts map[int]int, code any) int {
	if statusCounts == nil {
		return 0
	}
	switch v := code.(type) {
	case int:
		return statusCounts[v]
	case int64:
		if v < 0 || v > int64(maxHTTPStatusCodeDigits) {
			return 0
		}
		return statusCounts[int(v)]
	case float64:
		if v != float64(int64(v)) || v < 0 || v > float64(maxHTTPStatusCodeDigits) {
			return 0
		}
		return statusCounts[int(v)]
	case string:
		return countStatusMatchesString(statusCounts, v)
	default:
		return 0
	}
}

func countStatusMatchesString(statusCounts map[int]int, raw string) int {
	token := strings.TrimSpace(strings.ToLower(raw))
	if token == "" {
		return 0
	}
	if len(token) == 3 && token[1] == 'x' && token[2] == 'x' {
		classDigit := token[0]
		if classDigit < '1' || classDigit > '5' {
			return 0
		}
		base := int(classDigit-'0') * 100
		total := 0
		for code, count := range statusCounts {
			if code >= base && code < base+100 {
				total += count
			}
		}
		return total
	}
	// exact numeric string, e.g. "404"
	var code int
	for _, ch := range token {
		if ch < '0' || ch > '9' {
			return 0
		}
		code = code*10 + int(ch-'0')
		if code > maxHTTPStatusCodeDigits {
			return 0
		}
	}
	return statusCounts[code]
}

type ipGroupAutoAccumulator struct {
	ip               string
	requestCount     int
	status404Count   int
	ipHostCount      int
	clientErrorCount int
	serverErrorCount int
	lastSeen         time.Time
	statusCounts     map[int]int
}

// SyncDueWAFIPGroups syncs all enabled automatic/subscription IP groups that are due,
// and prunes expired members from other enabled custom automatic IP groups.
func SyncDueWAFIPGroups(ctx context.Context) error {
	now := time.Now().UTC()
	groups, err := cpsecurity.ListDueWAFIPGroups(ctx, now)
	if err != nil {
		return err
	}
	syncedIDs := make(map[uint]struct{}, len(groups))
	var syncErrs []error
	for _, group := range groups {
		if group != nil {
			syncedIDs[group.ID] = struct{}{}
		}
		if _, err := syncOpenFlareWAFIPGroup(ctx, group, now); err != nil && !errors.Is(err, ErrIPGroupSyncConflict) {
			logger.WarnF(ctx, "[OpenFlareWAF] sync due IP group %d (%s) failed: %v", group.ID, group.Name, err)
			syncErrs = append(syncErrs, fmt.Errorf("sync IP group %d (%s): %w", group.ID, group.Name, err))
		}
	}
	if pruneErr := pruneExpiredAutomaticWAFIPGroups(ctx, now, syncedIDs); pruneErr != nil {
		syncErrs = append(syncErrs, pruneErr)
	}
	return errors.Join(syncErrs...)
}

func isExtIPExpired(capturedAt time.Time, ttlSeconds int, now time.Time) bool {
	return ttlSeconds > 0 && !capturedAt.Add(time.Duration(ttlSeconds)*time.Second).After(now)
}

func pruneExpiredAutomaticWAFIPGroups(ctx context.Context, now time.Time, syncedIDs map[uint]struct{}) error {
	groups, err := cpsecurity.ListEnabledCustomAutomaticWAFIPGroups(ctx)
	if err != nil {
		return err
	}
	var pruneErrs []error
	for _, group := range groups {
		if err := pruneExpiredAutomaticWAFIPGroup(ctx, group, now, syncedIDs); err != nil {
			pruneErrs = append(pruneErrs, err)
		}
	}
	return errors.Join(pruneErrs...)
}

func pruneExpiredAutomaticWAFIPGroup(ctx context.Context, group *cpsecurity.WAFIPGroup, now time.Time, syncedIDs map[uint]struct{}) error {
	if group == nil {
		return nil
	}
	if _, alreadySynced := syncedIDs[group.ID]; alreadySynced {
		return nil
	}
	config, err := parseIPGroupAutoConfig(json.RawMessage(group.AutoConfig))
	if err != nil {
		logger.WarnF(ctx, "[OpenFlareWAF] parse auto_config for IP group %d (%s) during TTL prune failed: %v", group.ID, group.Name, err)
		return nil
	}
	if config.TTL <= 0 {
		return nil
	}
	existingExtIPs, err := decodeIPGroupExtIPs(group.ExtIPs)
	if err != nil {
		logger.WarnF(ctx, "[OpenFlareWAF] decode ext_ips for IP group %d (%s) during TTL prune failed: %v", group.ID, group.Name, err)
		return nil
	}
	activeExtIPs := make([]ipGroupExtIP, 0, len(existingExtIPs))
	activeSet := make(map[string]struct{}, len(existingExtIPs))
	expiredSet := make(map[string]struct{})
	for _, extIP := range existingExtIPs {
		if !iputil.IsPublicString(extIP.IP) || isExtIPExpired(extIP.CapturedAt, config.TTL, now) {
			expiredSet[extIP.IP] = struct{}{}
			continue
		}
		activeExtIPs = append(activeExtIPs, extIP)
		activeSet[extIP.IP] = struct{}{}
	}
	if len(activeExtIPs) == len(existingExtIPs) {
		return nil
	}
	currentIPs, err := cpsecurity.DecodeWAFIPList(group.IPList)
	if err != nil {
		logger.WarnF(ctx, "[OpenFlareWAF] decode ip_list for IP group %d (%s) during TTL prune failed: %v", group.ID, group.Name, err)
		return nil
	}
	remainingIPs := make([]string, 0, len(currentIPs))
	for _, ip := range currentIPs {
		if _, expired := expiredSet[ip]; expired {
			if _, stillActive := activeSet[ip]; !stillActive {
				continue
			}
		}
		remainingIPs = append(remainingIPs, ip)
	}
	normalizedIPs, err := normalizeIPList(remainingIPs)
	if err != nil {
		logger.WarnF(ctx, "[OpenFlareWAF] normalize ip_list for IP group %d (%s) during TTL prune failed: %v", group.ID, group.Name, err)
		return nil
	}
	extIPsJSON, err := json.Marshal(activeExtIPs)
	if err != nil {
		return fmt.Errorf("prune expired IP group %d (%s): %w", group.ID, group.Name, err)
	}
	ipListJSON, err := json.Marshal(normalizedIPs)
	if err != nil {
		return fmt.Errorf("prune expired IP group %d (%s): %w", group.ID, group.Name, err)
	}
	previousMembers := group.IPList
	group.IPList = string(ipListJSON)
	group.ExtIPs = string(extIPsJSON)
	applied, err := cpsecurity.UpdateWAFIPGroupMembers(ctx, group)
	if err != nil {
		logger.WarnF(ctx, "[OpenFlareWAF] persist TTL-pruned members for IP group %d (%s) failed: %v", group.ID, group.Name, err)
		return fmt.Errorf("prune expired IP group %d (%s): %w", group.ID, group.Name, err)
	}
	if applied && previousMembers != group.IPList {
		websocket.NotifyAgentConfigChanged(ctx)
	}
	return nil
}

func syncOpenFlareWAFIPGroup(ctx context.Context, group *cpsecurity.WAFIPGroup, now time.Time) (*IPGroupSyncResult, error) {
	if group == nil {
		return nil, gorm.ErrRecordNotFound
	}
	if group.BuiltinKey == cpsecurity.RiskGroupKey {
		return syncIPGroupRisk(ctx, group, now)
	}
	switch group.Type {
	case wafIPGroupTypeSubscription:
		return syncIPGroupSubscription(ctx, group, now)
	case wafIPGroupTypeAutomatic:
		return syncIPGroupAutomatic(ctx, group, now)
	default:
		return nil, &RuleValidationError{Err: errors.New("only automatic and subscription IP groups support synchronization")}
	}
}

func syncIPGroupSubscription(ctx context.Context, group *cpsecurity.WAFIPGroup, now time.Time) (*IPGroupSyncResult, error) {
	if group.BuiltinKey != "" && !group.Enabled {
		return nil, &RuleValidationError{Err: errors.New("enable the official subscription before synchronizing")}
	}
	content, err := downloadIPGroupSubscription(ctx, group)
	if err != nil {
		recordIPGroupSyncFailure(ctx, group, now, err)
		return nil, err
	}
	ips, err := parseGroupFeed(group, content)
	if err != nil {
		recordIPGroupSyncFailure(ctx, group, now, err)
		return nil, err
	}
	ipListJSON, err := json.Marshal(ips)
	if err != nil {
		return nil, err
	}
	nextSyncAt := now.Add(time.Duration(group.SyncIntervalMinutes) * time.Minute)
	previousMembers := group.IPList
	group.IPList = string(ipListJSON)
	group.LastSyncedAt = &now
	group.NextSyncAt = &nextSyncAt
	group.LastSyncStatus = ipGroupSyncSuccess
	group.LastSyncMessage = fmt.Sprintf("Synchronization completed; %d IP addresses or ranges", len(ips))
	return commitIPGroupSync(ctx, group, len(ips), previousMembers != group.IPList)
}

func syncIPGroupAutomatic(ctx context.Context, group *cpsecurity.WAFIPGroup, now time.Time) (*IPGroupSyncResult, error) {
	config, err := parseIPGroupAutoConfig(json.RawMessage(group.AutoConfig))
	if err != nil {
		recordIPGroupSyncFailure(ctx, group, now, err)
		return nil, err
	}

	existingExtIPs, err := decodeIPGroupExtIPs(group.ExtIPs)
	if err != nil {
		recordIPGroupSyncFailure(ctx, group, now, err)
		return nil, err
	}

	activeExtIPs := make([]ipGroupExtIP, 0, len(existingExtIPs))
	for _, extIP := range existingExtIPs {
		if !iputil.IsPublicString(extIP.IP) || isExtIPExpired(extIP.CapturedAt, config.TTL, now) {
			continue
		}
		activeExtIPs = append(activeExtIPs, extIP)
	}

	ips, err := evaluateParsedIPGroupAutoConfig(ctx, config, now)
	if err != nil {
		recordIPGroupSyncFailure(ctx, group, now, err)
		return nil, err
	}

	extIPMap := make(map[string]int)
	for idx, extIP := range activeExtIPs {
		extIPMap[extIP.IP] = idx
	}

	for _, ip := range ips {
		if idx, ok := extIPMap[ip]; ok {
			activeExtIPs[idx].CapturedAt = now
		} else {
			activeExtIPs = append(activeExtIPs, ipGroupExtIP{
				IP:         ip,
				CapturedAt: now,
			})
		}
	}

	finalIPs := make([]string, 0, len(activeExtIPs))
	for _, extIP := range activeExtIPs {
		finalIPs = append(finalIPs, extIP.IP)
	}
	finalIPs, err = normalizeIPList(finalIPs)
	if err != nil {
		recordIPGroupSyncFailure(ctx, group, now, err)
		return nil, err
	}

	extIPsJSON, err := json.Marshal(activeExtIPs)
	if err != nil {
		return nil, err
	}
	ipListJSON, err := json.Marshal(finalIPs)
	if err != nil {
		return nil, err
	}

	previousMembers := group.IPList
	nextSyncAt := now.Add(time.Duration(normalizeIPGroupSyncInterval(group.SyncIntervalMinutes)) * time.Minute)
	group.IPList = string(ipListJSON)
	group.ExtIPs = string(extIPsJSON)
	group.LastSyncedAt = &now
	group.NextSyncAt = &nextSyncAt
	group.LastSyncStatus = ipGroupSyncSuccess
	group.LastSyncMessage = fmt.Sprintf("Automatic rules completed; matched %d IPs, currently active %d IPs", len(ips), len(finalIPs))
	return commitIPGroupSync(ctx, group, len(finalIPs), previousMembers != group.IPList)
}

func commitIPGroupSync(ctx context.Context, group *cpsecurity.WAFIPGroup, count int, notify bool) (*IPGroupSyncResult, error) {
	applied, err := cpsecurity.UpdateWAFIPGroupSyncResult(ctx, group)
	if err != nil {
		return nil, err
	}
	if !applied {
		return nil, ErrIPGroupSyncConflict
	}
	if notify {
		websocket.NotifyAgentConfigChanged(ctx)
	}
	view, err := GetIPGroup(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	return &IPGroupSyncResult{
		Group:      *view,
		IPCount:    count,
		SyncedAt:   group.LastSyncedAt.Format(time.RFC3339),
		NextSyncAt: group.NextSyncAt.Format(time.RFC3339),
		Status:     group.LastSyncStatus,
		Message:    group.LastSyncMessage,
	}, nil
}

func recordIPGroupSyncFailure(ctx context.Context, group *cpsecurity.WAFIPGroup, now time.Time, syncErr error) {
	nextSyncAt := now.Add(time.Duration(normalizeIPGroupSyncInterval(group.SyncIntervalMinutes)) * time.Minute)
	group.LastSyncedAt = &now
	group.NextSyncAt = &nextSyncAt
	group.LastSyncStatus = "failed"
	group.LastSyncMessage = syncErr.Error()
	if _, err := cpsecurity.UpdateWAFIPGroupSyncResult(ctx, group); err != nil {
		logger.WarnF(ctx, "[OpenFlareWAF] persist sync failure status for IP group %d failed: %v", group.ID, err)
	}
}

func evaluateParsedIPGroupAutoConfig(ctx context.Context, config ipGroupAutoConfig, now time.Time) ([]string, error) {
	if len(config.Rules) == 0 {
		return []string{}, nil
	}
	programs := make([]*vm.Program, 0, len(config.Rules))
	for i, rule := range config.Rules {
		program, err := exprlang.Compile(rule.Expr, exprlang.Env(ipGroupAutoRuleEnv{}), exprlang.AsBool())
		if err != nil {
			return nil, fmt.Errorf("invalid expression in automatic rule %s: %w", displayIPGroupAutoRuleName(rule, i), err)
		}
		programs = append(programs, program)
	}
	lookback := config.lookbackDuration
	if lookback <= 0 {
		lookback = defaultWAFIPGroupAutoLookbackDur
	}
	aggregates, err := cpobs.ListAccessLogWAFIPAggregates(ctx, model.OpenFlareAccessLogQuery{
		Since: now.Add(-lookback),
		Until: now,
	})
	if err != nil {
		return nil, err
	}
	accumulators := make(map[string]*ipGroupAutoAccumulator, len(aggregates))
	for _, item := range aggregates {
		if item == nil {
			continue
		}
		ip, ok := normalizeIPLiteral(item.RemoteAddr)
		if !ok || !iputil.IsPublicString(ip) {
			continue
		}
		lastSeen := time.Time{}
		if item.LastSeenEpoch > 0 {
			lastSeen = time.Unix(item.LastSeenEpoch, 0).UTC()
		}
		statusCounts := make(map[int]int, len(item.StatusCounts))
		maps.Copy(statusCounts, item.StatusCounts)
		accumulators[ip] = &ipGroupAutoAccumulator{
			ip:               ip,
			requestCount:     item.RequestCount,
			status404Count:   item.Status404Count,
			ipHostCount:      item.IPHostCount,
			clientErrorCount: item.ClientErrorCount,
			serverErrorCount: item.ServerErrorCount,
			lastSeen:         lastSeen,
			statusCounts:     statusCounts,
		}
	}
	matched := make([]string, 0)
	for _, acc := range accumulators {
		env := acc.toExprEnv()
		for _, program := range programs {
			output, err := exprlang.Run(program, env)
			if err != nil {
				return nil, fmt.Errorf("failed to execute automatic rule: %w", err)
			}
			if matchedRule, ok := output.(bool); ok && matchedRule {
				matched = append(matched, acc.ip)
				break
			}
		}
	}
	return normalizeIPList(matched)
}

func (acc *ipGroupAutoAccumulator) toExprEnv() ipGroupAutoRuleEnv {
	env := ipGroupAutoRuleEnv{
		IP:               acc.ip,
		RequestCount:     acc.requestCount,
		Status404Count:   acc.status404Count,
		IPHostCount:      acc.ipHostCount,
		ClientErrorCount: acc.clientErrorCount,
		ServerErrorCount: acc.serverErrorCount,
		statusCounts:     acc.statusCounts,
	}
	if acc.requestCount > 0 {
		env.Status404Ratio = float64(acc.status404Count) / float64(acc.requestCount)
		env.IPHostRatio = float64(acc.ipHostCount) / float64(acc.requestCount)
	}
	if !acc.lastSeen.IsZero() {
		env.LastSeenUnix = acc.lastSeen.Unix()
	}
	return env
}

func displayIPGroupAutoRuleName(rule ipGroupAutoRule, index int) string {
	if rule.Name != "" {
		return rule.Name
	}
	return fmt.Sprintf("#%d", index+1)
}

func normalizeIPLiteral(value string) (string, bool) {
	host := strings.TrimSpace(value)
	if host == "" {
		return "", false
	}
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "", false
	}
	return addr.String(), true
}

var ipGroupSubscriptionClient = artifactfetch.NewPublicClient(ipGroupSubscriptionTimeout, true)

func downloadIPGroupSubscription(ctx context.Context, group *cpsecurity.WAFIPGroup) ([]byte, error) {
	rawURL := group.SubscriptionURL
	if err := validateSubscriptionURL(rawURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to download subscription: %w", err)
	}
	if req.URL.User != nil || req.URL.Fragment != "" {
		return nil, errors.New("invalid subscription URL")
	}
	client := *ipGroupSubscriptionClient
	if group.BuiltinKey != "" {
		// Provider URLs are pinned by migration; a redirect is a source change.
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	resp, err := client.Do(req) //nolint:gosec // transport and redirects only allow public addresses
	if err != nil {
		return nil, errors.New("failed to download subscription")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (group.BuiltinKey != "" && resp.StatusCode != http.StatusOK) {
		return nil, fmt.Errorf("subscription returned status code %d", resp.StatusCode)
	}
	var buffer bytes.Buffer
	reader := io.LimitReader(resp.Body, maxWAFIPGroupSubscriptionBytes+1)
	if _, err := buffer.ReadFrom(reader); err != nil {
		return nil, fmt.Errorf("failed to read subscription content: %w", err)
	}
	if buffer.Len() > maxWAFIPGroupSubscriptionBytes {
		return nil, fmt.Errorf("subscription content must not exceed %d bytes", maxWAFIPGroupSubscriptionBytes)
	}
	return buffer.Bytes(), nil
}

func parseIPGroupSubscription(content []byte, format string, mappingRule string) ([]string, error) {
	switch normalizeIPGroupSubscriptionFormat(format) {
	case wafIPGroupSubscriptionFormatJSON:
		items, err := parseIPGroupJSONSubscription(content, mappingRule)
		if err != nil {
			return nil, err
		}
		return normalizeIPList(items)
	default:
		return normalizeIPList(parseIPGroupTextSubscription(string(content)))
	}
}

func parseIPGroupTextSubscription(text string) []string {
	lines := strings.Split(text, "\n")
	items := make([]string, 0, len(lines))
	for _, line := range lines {
		item := strings.TrimSpace(line)
		if item == "" || strings.HasPrefix(item, "#") {
			continue
		}
		items = append(items, item)
	}
	return items
}

func parseIPGroupJSONSubscription(content []byte, mappingRule string) ([]string, error) {
	var payload any
	if err := json.Unmarshal(content, &payload); err != nil {
		return nil, fmt.Errorf("failed to parse JSON subscription: %w", err)
	}
	nodes, err := selectJSONMappingNodes(payload, mappingRule)
	if err != nil {
		return nil, err
	}
	items := make([]string, 0, len(nodes))
	for _, node := range nodes {
		collectJSONStrings(node, &items)
	}
	if len(items) == 0 {
		return nil, errors.New("no IP addresses or ranges were parsed from the JSON subscription")
	}
	return items, nil
}

func selectJSONMappingNodes(payload any, mappingRule string) ([]any, error) {
	rule := strings.TrimSpace(mappingRule)
	if rule == "" || rule == "$" {
		return []any{payload}, nil
	}
	rule = strings.TrimPrefix(rule, "$.")
	nodes := []any{payload}
	for rawSegment := range strings.SplitSeq(rule, ".") {
		segment := strings.TrimSpace(rawSegment)
		if segment == "" {
			continue
		}
		expandArray := strings.HasSuffix(segment, "[]")
		segment = strings.TrimSuffix(segment, "[]")
		next := make([]any, 0)
		for _, node := range nodes {
			object, ok := node.(map[string]any)
			if !ok {
				continue
			}
			value, ok := object[segment]
			if !ok {
				continue
			}
			if expandArray {
				array, ok := value.([]any)
				if !ok {
					continue
				}
				next = append(next, array...)
			} else {
				next = append(next, value)
			}
		}
		nodes = next
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("JSON mapping rule %q did not match any content", mappingRule)
	}
	return nodes, nil
}

func collectJSONStrings(node any, items *[]string) {
	switch value := node.(type) {
	case string:
		*items = append(*items, value)
	case []any:
		for _, item := range value {
			collectJSONStrings(item, items)
		}
	}
}
