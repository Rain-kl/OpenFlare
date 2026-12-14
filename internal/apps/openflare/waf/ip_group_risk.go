// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/pkg/geoip/iputil"
)

const (
	defaultRiskIPGroupSyncIntervalMinutes = 5
	maxRiskScore                          = 100
)

type riskConfig struct {
	Threshold *int `json:"score_threshold"`
}

func parseRiskConfig(raw []byte) (riskConfig, error) {
	var cfg riskConfig
	if json.Unmarshal(raw, &cfg) != nil || cfg.Threshold == nil || *cfg.Threshold < 0 || *cfg.Threshold > maxRiskScore {
		return cfg, errors.New("score_threshold must be an integer between 0 and 100")
	}
	return cfg, nil
}

func updateRiskGroup(group *cpsecurity.WAFIPGroup, input IPGroupInput) (*cpsecurity.WAFIPGroup, error) {
	if input.Type != group.Type || input.Name != group.Name || len(input.IPList) != 0 {
		return nil, errors.New("built-in group identity and membership are managed by the system")
	}
	cfg, err := parseRiskConfig(input.AutoConfig)
	if err != nil {
		return nil, err
	}
	config, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	group.Enabled = input.Enabled
	group.AutoConfig = string(config)
	if input.SyncIntervalMinutes > 0 {
		group.SyncIntervalMinutes = normalizeIPGroupSyncInterval(input.SyncIntervalMinutes)
	}
	return group, nil
}

func isQualifiedRiskReview(r cpsecurity.Review, threshold int, now time.Time) bool {
	if r.ModelVersion == "" || r.AssessedAt.IsZero() || r.AssessedAt.After(now) {
		return false
	}
	if r.Observed <= 0 || r.Eligible < 0 || r.Eligible > r.Observed || (r.Eligible == 0 && r.LegacyHits == 0) {
		return false
	}
	return r.Score > threshold && r.Score <= maxRiskScore
}

func buildRiskGroupEntries(reviews []cpsecurity.Review, threshold int, now time.Time) []ipGroupExtIP {
	byIP := make(map[string]ipGroupExtIP, len(reviews))
	for _, r := range reviews {
		if !isQualifiedRiskReview(r, threshold, now) {
			continue
		}
		addr, parseErr := netip.ParseAddr(strings.TrimSpace(r.IP))
		if parseErr != nil || !addr.IsValid() || addr.Zone() != "" {
			continue
		}
		canonical := addr.Unmap().String()
		if !iputil.IsPublicString(canonical) {
			continue
		}
		score := r.Score
		confidence := float64(r.Eligible) / float64(r.Observed)
		capturedAt := r.AssessedAt.UTC()
		if prev, exists := byIP[canonical]; !exists || capturedAt.After(prev.CapturedAt) {
			byIP[canonical] = ipGroupExtIP{
				IP:         canonical,
				CapturedAt: capturedAt,
				Score:      &score,
				Confidence: &confidence,
			}
		}
	}
	entries := make([]ipGroupExtIP, 0, len(byIP))
	for _, entry := range byIP {
		entries = append(entries, entry)
	}
	slices.SortFunc(entries, func(a, b ipGroupExtIP) int {
		return strings.Compare(a.IP, b.IP)
	})
	return entries
}

// syncIPGroupRisk pulls scored IP profiles strictly above the threshold and replaces group members.
func syncIPGroupRisk(ctx context.Context, group *cpsecurity.WAFIPGroup, now time.Time) (*IPGroupSyncResult, error) {
	if !group.Enabled {
		return nil, &RuleValidationError{Err: errors.New("enable the built-in IP group before synchronizing")}
	}
	cfg, err := parseRiskConfig([]byte(group.AutoConfig))
	if err != nil {
		recordIPGroupSyncFailure(ctx, group, now, err)
		return nil, err
	}
	reviews, err := cpsecurity.ListScoredReviewsAbove(ctx, *cfg.Threshold, now)
	if err != nil {
		recordIPGroupSyncFailure(ctx, group, now, err)
		return nil, err
	}
	entries := buildRiskGroupEntries(reviews, *cfg.Threshold, now)
	ips := make([]string, 0, len(entries))
	for _, entry := range entries {
		ips = append(ips, entry.IP)
	}
	ext, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(ips)
	if err != nil {
		return nil, err
	}
	interval := group.SyncIntervalMinutes
	if interval <= 0 {
		interval = defaultRiskIPGroupSyncIntervalMinutes
	}
	interval = normalizeIPGroupSyncInterval(interval)
	nextSyncAt := now.Add(time.Duration(interval) * time.Minute)
	previousMembers := group.IPList
	group.IPList, group.ExtIPs = string(data), string(ext)
	group.LastSyncedAt, group.NextSyncAt = &now, &nextSyncAt
	group.LastSyncStatus = ipGroupSyncSuccess
	group.LastSyncMessage = fmt.Sprintf("Synchronization completed; %d high-risk IP addresses", len(ips))
	return commitIPGroupSync(ctx, group, len(ips), previousMembers != group.IPList)
}
