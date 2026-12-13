// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	wafIPGroupTypeManual       = "manual"
	wafIPGroupTypeAutomatic    = "automatic"
	wafIPGroupTypeSubscription = "subscription"

	wafIPGroupSubscriptionFormatText = "text"
	wafIPGroupSubscriptionFormatJSON = "json"

	defaultWAFIPGroupSyncIntervalMinutes = 1440
	minWAFIPGroupSyncIntervalMinutes     = 1
	maxWAFIPGroupSyncIntervalMinutes     = 43200
)

// IPGroupInput is the create/update payload for WAF IP groups.
type IPGroupInput struct {
	Name                    string          `json:"name"`
	Type                    string          `json:"type"`
	Enabled                 bool            `json:"enabled"`
	IPList                  []string        `json:"ip_list"`
	AutoConfig              json.RawMessage `json:"auto_config"`
	SubscriptionURL         string          `json:"subscription_url"`
	SubscriptionFormat      string          `json:"subscription_format"`
	SubscriptionMappingRule string          `json:"subscription_mapping_rule"`
	SyncIntervalMinutes     int             `json:"sync_interval_minutes"`
}

// IPGroupExtIPView is an external IP entry in API responses.
type IPGroupExtIPView struct {
	Score      *int     `json:"score,omitempty"`
	Confidence *float64 `json:"confidence,omitempty"`
	IP         string   `json:"ip"`
	CapturedAt string   `json:"captured_at"`
}

// IPGroupView is the API view for a WAF IP group.
type IPGroupView struct {
	MemberCountries         *map[string]string `json:"member_countries,omitempty"` // ISO codes from the local MMDB; absent if not requested or unavailable.
	BuiltinKey              string             `json:"builtin_key,omitempty"`
	ID                      uint               `json:"id"`
	Name                    string             `json:"name"`
	Type                    string             `json:"type"`
	Enabled                 bool               `json:"enabled"`
	IPList                  []string           `json:"ip_list"`
	AutoConfig              json.RawMessage    `json:"auto_config"`
	ExtIPs                  []IPGroupExtIPView `json:"ext_ips"`
	SubscriptionURL         string             `json:"subscription_url"`
	SubscriptionFormat      string             `json:"subscription_format"`
	SubscriptionMappingRule string             `json:"subscription_mapping_rule"`
	SyncIntervalMinutes     int                `json:"sync_interval_minutes"`
	LastSyncedAt            string             `json:"last_synced_at,omitempty"`
	NextSyncAt              string             `json:"next_sync_at,omitempty"`
	LastSyncStatus          string             `json:"last_sync_status"`
	LastSyncMessage         string             `json:"last_sync_message"`
	ReferencedByRuleCount   int                `json:"referenced_by_rule_count"`
	CreatedAt               string             `json:"created_at"`
	UpdatedAt               string             `json:"updated_at"`
}

// IPGroupSyncResult is the response for manual IP group sync.
type IPGroupSyncResult struct {
	Group      IPGroupView `json:"group"`
	IPCount    int         `json:"ip_count"`
	SyncedAt   string      `json:"synced_at"`
	NextSyncAt string      `json:"next_sync_at"`
	Status     string      `json:"status"`
	Message    string      `json:"message"`
}

type ipGroupExtIP struct {
	Score      *int      `json:"score,omitempty"`
	Confidence *float64  `json:"confidence,omitempty"`
	IP         string    `json:"ip"`
	CapturedAt time.Time `json:"captured_at"`
}

// ListIPGroups returns all WAF IP groups.
func ListIPGroups(ctx context.Context) ([]IPGroupView, error) {
	groups, err := cpsecurity.ListWAFIPGroups(ctx)
	if err != nil {
		return nil, err
	}
	referenceCounts, err := loadIPGroupReferenceCounts(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]IPGroupView, 0, len(groups))
	for _, group := range groups {
		view, buildErr := buildIPGroupView(group, referenceCounts[group.ID])
		if buildErr != nil {
			return nil, buildErr
		}
		views = append(views, view)
	}
	return views, nil
}

// GetIPGroup returns a WAF IP group by id.
func GetIPGroup(ctx context.Context, id uint) (*IPGroupView, error) {
	return getIPGroup(ctx, id, false)
}

func getIPGroup(ctx context.Context, id uint, countries bool) (*IPGroupView, error) {
	group, err := cpsecurity.GetWAFIPGroupByID(ctx, id)
	if err != nil {
		return nil, err
	}
	referenceCounts, err := loadIPGroupReferenceCounts(ctx)
	if err != nil {
		return nil, err
	}
	view, err := buildIPGroupView(group, referenceCounts[group.ID])
	if err != nil {
		return nil, err
	}
	if countries {
		found, lookupErr := geoip.MemberCountries(ctx, view.IPList)
		if lookupErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			logger.WarnF(ctx, "[WAF] group member country lookup unavailable: %v", lookupErr)
		} else {
			view.MemberCountries = &found
		}
	}
	return &view, nil
}

// CreateIPGroup creates a WAF IP group.
func CreateIPGroup(ctx context.Context, input IPGroupInput) (*IPGroupView, error) {
	group, err := buildIPGroup(nil, input)
	if err != nil {
		return nil, &RuleValidationError{Err: err}
	}
	if err = cpsecurity.CreateWAFIPGroup(ctx, group); err != nil {
		return nil, err
	}
	websocket.NotifyAgentConfigChanged(ctx)
	return GetIPGroup(ctx, group.ID)
}

// UpdateIPGroup updates a WAF IP group.
func UpdateIPGroup(ctx context.Context, id uint, input IPGroupInput) (*IPGroupView, error) {
	group, err := cpsecurity.GetWAFIPGroupByID(ctx, id)
	if err != nil {
		return nil, err
	}
	group, err = buildIPGroup(group, input)
	if err != nil {
		return nil, &RuleValidationError{Err: err}
	}
	if err = cpsecurity.UpdateWAFIPGroup(ctx, group); err != nil {
		return nil, err
	}
	websocket.NotifyAgentConfigChanged(ctx)
	return GetIPGroup(ctx, group.ID)
}

// DeleteIPGroup deletes a WAF IP group when not referenced.
func DeleteIPGroup(ctx context.Context, id uint) error {
	group, err := cpsecurity.GetWAFIPGroupByID(ctx, id)
	if err != nil {
		return err
	}
	if group.BuiltinKey != "" {
		return &RuleValidationError{Err: errors.New("built-in IP groups cannot be deleted")}
	}
	counts, err := loadIPGroupReferenceCounts(ctx)
	if err != nil {
		return err
	}
	if counts[group.ID] > 0 {
		return errIPGroupReferenced
	}
	return cpsecurity.DeleteWAFIPGroup(ctx, group.ID)
}

// SyncIPGroup synchronizes a subscription or automatic WAF IP group.
func SyncIPGroup(ctx context.Context, id uint) (*IPGroupSyncResult, error) {
	group, err := cpsecurity.GetWAFIPGroupByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return syncOpenFlareWAFIPGroup(ctx, group, time.Now().UTC())
}

func loadIPGroupReferenceCounts(ctx context.Context) (map[uint]int, error) {
	groups, err := cpsecurity.ListWAFRuleGroups(ctx)
	if err != nil {
		return nil, err
	}
	counts := make(map[uint]int)
	for _, group := range groups {
		graph := DefaultRuleGraph()
		if strings.TrimSpace(group.Graph) != "" {
			if err = json.Unmarshal([]byte(group.Graph), &graph); err != nil {
				return nil, fmt.Errorf("decode WAF rule %d graph: %w", group.ID, err)
			}
		}
		for _, id := range ReferencedIPGroupIDs(graph) {
			counts[id]++
		}
	}
	return counts, nil
}

func decodeIPGroupExtIPs(raw string) ([]ipGroupExtIP, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return []ipGroupExtIP{}, nil
	}
	var extIPs []ipGroupExtIP
	if err := json.Unmarshal([]byte(trimmed), &extIPs); err != nil {
		return nil, err
	}
	return extIPs, nil
}

func pruneIPGroupExtIPs(group *cpsecurity.WAFIPGroup, ipList []string) error {
	if group == nil {
		return nil
	}
	allowed := make(map[string]struct{}, len(ipList))
	for _, ip := range ipList {
		allowed[ip] = struct{}{}
	}
	extIPs, err := decodeIPGroupExtIPs(group.ExtIPs)
	if err != nil {
		return err
	}
	pruned := make([]ipGroupExtIP, 0, len(extIPs))
	for _, extIP := range extIPs {
		if _, ok := allowed[extIP.IP]; ok {
			pruned = append(pruned, extIP)
		}
	}
	extIPsJSON, err := json.Marshal(pruned)
	if err != nil {
		return err
	}
	group.ExtIPs = string(extIPsJSON)
	return nil
}

func normalizeIPList(items []string) ([]string, error) {
	normalized := make([]string, 0, len(items))
	for _, raw := range items {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			prefix, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("%s is not a valid IP range", item)
			}
			item = prefix.Masked().String()
		} else {
			addr, err := netip.ParseAddr(item)
			if err != nil {
				return nil, fmt.Errorf("%s is not a valid IP address", item)
			}
			item = addr.String()
		}
		normalized = append(normalized, item)
	}
	return sortedUnique(normalized), nil
}

func validateSubscriptionURL(rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return errors.New("invalid subscription URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("subscription URL must use HTTP or HTTPS")
	}
	return nil
}

func normalizeIPGroupType(value string) string {
	switch strings.TrimSpace(value) {
	case wafIPGroupTypeManual, "":
		return wafIPGroupTypeManual
	case wafIPGroupTypeAutomatic:
		return wafIPGroupTypeAutomatic
	case wafIPGroupTypeSubscription:
		return wafIPGroupTypeSubscription
	default:
		return ""
	}
}

func normalizeIPGroupSubscriptionFormat(value string) string {
	switch strings.TrimSpace(value) {
	case wafIPGroupSubscriptionFormatJSON:
		return wafIPGroupSubscriptionFormatJSON
	default:
		return wafIPGroupSubscriptionFormatText
	}
}

func normalizeIPGroupSyncInterval(value int) int {
	if value <= 0 {
		return defaultWAFIPGroupSyncIntervalMinutes
	}
	if value < minWAFIPGroupSyncIntervalMinutes {
		return minWAFIPGroupSyncIntervalMinutes
	}
	if value > maxWAFIPGroupSyncIntervalMinutes {
		return maxWAFIPGroupSyncIntervalMinutes
	}
	return value
}

func nextIPGroupSyncAt(groupType string, enabled bool, interval int, current *time.Time) *time.Time {
	if (groupType != wafIPGroupTypeSubscription && groupType != wafIPGroupTypeAutomatic) || !enabled {
		return nil
	}
	if current != nil && current.After(time.Now().UTC()) {
		return current
	}
	next := time.Now().UTC().Add(time.Duration(normalizeIPGroupSyncInterval(interval)) * time.Minute)
	return &next
}

func buildIPGroup(group *cpsecurity.WAFIPGroup, input IPGroupInput) (*cpsecurity.WAFIPGroup, error) {
	if group != nil && group.BuiltinKey != "" {
		if group.Type == wafIPGroupTypeSubscription {
			return updateOfficialSubscription(group, input)
		}
		return updateRiskGroup(group, input)
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, errors.New("IP group name must not be empty")
	}
	groupType := normalizeIPGroupType(input.Type)
	if groupType == "" {
		return nil, errors.New("invalid IP group type")
	}
	ipList := input.IPList
	subscriptionURL := ""
	subscriptionFormat := normalizeIPGroupSubscriptionFormat(input.SubscriptionFormat)
	mappingRule := strings.TrimSpace(input.SubscriptionMappingRule)
	syncInterval := normalizeIPGroupSyncInterval(input.SyncIntervalMinutes)
	autoConfig := "{}"

	switch groupType {
	case wafIPGroupTypeManual:
		subscriptionFormat = wafIPGroupSubscriptionFormatText
		mappingRule = ""
	case wafIPGroupTypeAutomatic:
		normalizedConfig, err := normalizeIPGroupAutoConfig(input.AutoConfig)
		if err != nil {
			return nil, err
		}
		autoConfig = normalizedConfig
		subscriptionFormat = wafIPGroupSubscriptionFormatText
		mappingRule = ""
	case wafIPGroupTypeSubscription:
		subscriptionURL = strings.TrimSpace(input.SubscriptionURL)
		if err := validateSubscriptionURL(subscriptionURL); err != nil {
			return nil, err
		}
	}

	normalizedIPs, err := normalizeIPList(ipList)
	if err != nil {
		return nil, err
	}
	ipListJSON, err := json.Marshal(normalizedIPs)
	if err != nil {
		return nil, err
	}
	if group == nil {
		group = &cpsecurity.WAFIPGroup{}
		group.ExtIPs = "[]"
	}
	group.Name = name
	group.Type = groupType
	group.Enabled = input.Enabled
	group.IPList = string(ipListJSON)
	if groupType == wafIPGroupTypeAutomatic {
		if err := pruneIPGroupExtIPs(group, normalizedIPs); err != nil {
			return nil, err
		}
	}
	group.AutoConfig = autoConfig
	group.SubscriptionURL = subscriptionURL
	group.SubscriptionFormat = subscriptionFormat
	group.SubscriptionMappingRule = mappingRule
	group.SyncIntervalMinutes = syncInterval
	group.NextSyncAt = nextIPGroupSyncAt(group.Type, group.Enabled, syncInterval, group.NextSyncAt)
	return group, nil
}

func buildIPGroupView(group *cpsecurity.WAFIPGroup, referenceCount int) (IPGroupView, error) {
	if group == nil {
		return IPGroupView{}, errors.New("waf ip group is nil")
	}
	ips, err := cpsecurity.DecodeWAFIPList(group.IPList)
	if err != nil {
		return IPGroupView{}, err
	}
	autoConfig := json.RawMessage(strings.TrimSpace(group.AutoConfig))
	if len(autoConfig) == 0 {
		autoConfig = json.RawMessage("{}")
	}
	extIPs, err := decodeIPGroupExtIPs(group.ExtIPs)
	if err != nil {
		return IPGroupView{}, err
	}
	viewExtIPs := make([]IPGroupExtIPView, 0, len(extIPs))
	for _, extIP := range extIPs {
		viewExtIPs = append(viewExtIPs, IPGroupExtIPView{
			Score: extIP.Score, Confidence: extIP.Confidence,
			IP:         extIP.IP,
			CapturedAt: extIP.CapturedAt.Format(time.RFC3339),
		})
	}
	view := IPGroupView{
		BuiltinKey:              group.BuiltinKey,
		ID:                      group.ID,
		Name:                    group.Name,
		Type:                    group.Type,
		Enabled:                 group.Enabled,
		IPList:                  ips,
		AutoConfig:              autoConfig,
		ExtIPs:                  viewExtIPs,
		SubscriptionURL:         group.SubscriptionURL,
		SubscriptionFormat:      group.SubscriptionFormat,
		SubscriptionMappingRule: group.SubscriptionMappingRule,
		SyncIntervalMinutes:     group.SyncIntervalMinutes,
		LastSyncStatus:          group.LastSyncStatus,
		LastSyncMessage:         group.LastSyncMessage,
		ReferencedByRuleCount:   referenceCount,
		CreatedAt:               group.CreatedAt.Format(time.RFC3339),
		UpdatedAt:               group.UpdatedAt.Format(time.RFC3339),
	}
	if group.LastSyncedAt != nil {
		view.LastSyncedAt = group.LastSyncedAt.Format(time.RFC3339)
	}
	if group.NextSyncAt != nil {
		view.NextSyncAt = group.NextSyncAt.Format(time.RFC3339)
	}
	return view, nil
}
