// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
)

const (
	attackLevelOff          = "off"
	attackLevelObserve      = "observe"
	minAttackBlockThreshold = 1
	maxAttackBlockThreshold = 1000
)

var attackCategories = map[string]struct{}{
	"sql_injection": {}, "xss": {}, "malicious_upload": {}, "path_traversal": {},
	"file_inclusion": {}, "command_injection": {}, "ssrf": {}, "xxe": {},
	"crlf_injection": {}, "csrf": {}, "java_injection": {},
	"java_deserialization": {}, "php_injection": {}, "php_deserialization": {},
	"template_injection": {}, "generic_injection": {}, "malformed_http": {},
}

var (
	retiredAttackCategories = []string{"asp_injection"}
	retiredAttackRuleIDs    = []string{"11131", "11132"}
)

// AttackGroupView defines a group's name, category levels, per-rule overrides, and block threshold.
type AttackGroupView = cpsecurity.AttackGroup // @name model.OpenFlareAttackGroup

// AttackGroupInput is the request shape for an attack protection group.
type AttackGroupInput struct {
	// Display name for the attack protection group.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"100"`
	// Category-to-level map. Levels are off, observe, essential, balanced, or strict. Omitted categories are disabled.
	Levels map[string]string `json:"levels" binding:"required"`
	// Decimal CRS rule IDs mapped to off, enabled, or observe. Omit on update to retain overrides; {} clears them.
	RuleOverrides map[string]string `json:"rule_overrides"`
	// Cumulative raw evidence threshold triggering block (1-1000, default 70). Omit on update to retain existing threshold.
	BlockThreshold *int `json:"block_threshold" minimum:"1" maximum:"1000"`
}

// ListAttackGroups returns all selectable attack protection groups.
func ListAttackGroups(ctx context.Context) ([]AttackGroupView, error) {
	return cpsecurity.ListAttackGroups(ctx, nil)
}

// SaveAttackGroup creates or updates an attack protection group.
func SaveAttackGroup(ctx context.Context, id uint, input AttackGroupInput) (*AttackGroupView, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsRune(name, '\x00') {
		return nil, &RuleValidationError{Err: errors.New(errAttackGroupName)}
	}
	if input.Levels == nil {
		return nil, &RuleValidationError{Err: errors.New(errAttackGroupLevels)}
	}
	for category, level := range input.Levels {
		_, validCategory := attackCategories[category]
		if !validCategory || !validAttackLevel(level) {
			return nil, &RuleValidationError{Err: errors.New(errAttackGroupLevels)}
		}
	}
	for key, action := range input.RuleOverrides {
		ruleID, err := strconv.ParseUint(key, 10, 32)
		_, known := slices.BinarySearch(attackRuleIDs, uint32(ruleID))
		if err != nil || !known || key != strconv.FormatUint(ruleID, 10) ||
			(action != attackLevelOff && action != "enabled" && action != attackLevelObserve) {
			return nil, &RuleValidationError{Err: fmt.Errorf(errAttackRuleOverride, key)}
		}
	}
	var blockThreshold uint
	if input.BlockThreshold != nil {
		if *input.BlockThreshold < minAttackBlockThreshold || *input.BlockThreshold > maxAttackBlockThreshold {
			return nil, &RuleValidationError{Err: errors.New(errAttackGroupThreshold)}
		}
		blockThreshold = uint(*input.BlockThreshold)
	} else if id == 0 {
		blockThreshold = cpsecurity.DefaultAttackGroupBlockThreshold
	}
	group := &cpsecurity.AttackGroup{
		ID:             id,
		Name:           name,
		Levels:         input.Levels,
		RuleOverrides:  input.RuleOverrides,
		BlockThreshold: blockThreshold,
	}
	if err := cpsecurity.SaveAttackGroup(ctx, group); err != nil {
		return nil, err
	}
	return group, nil
}

func validAttackLevel(level string) bool {
	switch level {
	case attackLevelOff, attackLevelObserve, "essential", "balanced", "strict":
		return true
	default:
		return false
	}
}

// DeleteAttackGroup removes a group only if no stored flow references it.
func DeleteAttackGroup(ctx context.Context, id uint) error {
	return cpsecurity.DeleteAttackGroup(ctx, id, func(raw string) (bool, error) {
		if strings.TrimSpace(raw) == "" {
			return false, nil
		}
		var graph RuleGraph
		if err := json.Unmarshal([]byte(raw), &graph); err != nil {
			return false, err
		}
		for _, node := range graph.Nodes {
			if node.Type != RuleNodeSecurityCheck {
				continue
			}
			var config SecurityCheckConfig
			if err := json.Unmarshal(node.Config, &config); err != nil {
				return false, err
			}
			if config.AttackGroupID != nil && *config.AttackGroupID == id {
				return true, nil
			}
		}
		return false, nil
	})
}

func loadAttackGroupReferences(ctx context.Context, graphs ...RuntimeRuleGraph) (map[uint]cpsecurity.AttackGroup, error) {
	var ids []uint
	for _, graph := range graphs {
		for _, node := range graph.Nodes {
			if config, ok := node.Config.(SecurityCheckConfig); ok && config.AttackGroupID != nil {
				ids = append(ids, *config.AttackGroupID)
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	groups, err := cpsecurity.ListAttackGroups(ctx, sortedUnique(ids))
	if err != nil {
		return nil, err
	}
	byID := make(map[uint]cpsecurity.AttackGroup, len(groups))
	for _, group := range groups {
		byID[group.ID] = group
	}
	for _, id := range ids {
		if _, ok := byID[id]; !ok {
			return nil, &RuleValidationError{Err: fmt.Errorf(errAttackGroupReference, id)}
		}
	}
	return byID, nil
}

// ResolveAttackGroups copies referenced policies into the snapshot. Only upgraded Edge
// binaries understand the explicit runtime node, so older nodes reject it atomically.
func ResolveAttackGroups(ctx context.Context, graphs ...RuntimeRuleGraph) error {
	groups, err := loadAttackGroupReferences(ctx, graphs...)
	if err != nil {
		return err
	}
	for _, graph := range graphs {
		for id, node := range graph.Nodes {
			if cfg, ok := node.Config.(SecurityCheckConfig); ok && cfg.AttackGroupID != nil {
				group := groups[*cfg.AttackGroupID]
				levels := maps.Clone(group.Levels)
				for _, category := range retiredAttackCategories {
					delete(levels, category)
				}
				if levels["malformed_http"] == attackLevelOff {
					delete(levels, "malformed_http")
				}
				ruleOverrides := maps.Clone(group.RuleOverrides)
				for _, ruleID := range retiredAttackRuleIDs {
					delete(ruleOverrides, ruleID)
				}
				var threshold uint
				if group.BlockThreshold != 0 && group.BlockThreshold != cpsecurity.DefaultAttackGroupBlockThreshold {
					threshold = group.BlockThreshold
				}
				node.Type = "attack_protection"
				node.Config = runtimeAttackGroup{
					ID: group.ID, Name: group.Name, Levels: levels, RuleOverrides: ruleOverrides, BlockThreshold: threshold,
				}
				graph.Nodes[id] = node
			}
		}
	}
	return nil
}

type runtimeAttackGroup struct {
	ID             uint              `json:"id"`
	Name           string            `json:"name"`
	Levels         map[string]string `json:"levels"`
	RuleOverrides  map[string]string `json:"rule_overrides,omitempty"`
	BlockThreshold uint              `json:"block_threshold,omitempty"`
}
