// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
)

type riskConfig struct {
	Threshold *int `json:"score_threshold"`
}

func parseRiskConfig(raw []byte) (riskConfig, error) {
	const maxScore = 100
	var cfg riskConfig
	if json.Unmarshal(raw, &cfg) != nil || cfg.Threshold == nil || *cfg.Threshold < 0 || *cfg.Threshold > maxScore {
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
	return group, nil
}

// ApplyIPRiskSnapshot accepts a complete assessment batch, never one profile
// page or a WAF decision. A nil batch means the engine is not connected.
// Only the scoring pipeline can submit a batch; there is no HTTP write route.
func ApplyIPRiskSnapshot(ctx context.Context, at time.Time, scores map[netip.Addr]cpobs.IPAssessment) error {
	if scores == nil {
		return nil
	}
	group, err := cpsecurity.RiskIPGroup(ctx)
	if err != nil || !group.Enabled {
		return err
	}
	cfg, err := parseRiskConfig([]byte(group.AutoConfig))
	if err != nil {
		return err
	}
	entries := make([]ipGroupExtIP, 0)
	for ip, value := range scores {
		if ip.Is4In6() {
			if _, canonical := scores[ip.Unmap()]; canonical {
				continue
			}
		}
		if !ip.IsValid() || ip.Zone() != "" || !value.Above(*cfg.Threshold, at) {
			continue
		}
		entries = append(entries, ipGroupExtIP{
			IP: ip.Unmap().String(), CapturedAt: value.AssessedAt.UTC(), Score: value.Score, Confidence: value.Confidence,
		})
	}
	slices.SortFunc(entries, func(a, b ipGroupExtIP) int {
		return strings.Compare(a.IP, b.IP)
	})
	ips := make([]string, 0, len(entries))
	for _, entry := range entries {
		ips = append(ips, entry.IP)
	}
	ext, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	data, err := json.Marshal(ips)
	if err != nil {
		return err
	}
	at = at.UTC()
	group.IPList, group.ExtIPs = string(data), string(ext)
	group.LastSyncedAt, group.LastSyncStatus = &at, ipGroupSyncSuccess
	applied, err := cpsecurity.UpdateWAFIPGroupSyncResult(ctx, group)
	if err == nil && applied {
		websocket.NotifyAgentConfigChanged(ctx)
	}
	return err
}
