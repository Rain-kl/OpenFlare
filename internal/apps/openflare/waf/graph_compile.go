// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
)

// RuntimeRuleGraph is the compact graph loaded by the request runtime.
// Nodes are indexed by ID so execution does not scan the editor node list.
type RuntimeRuleGraph struct {
	Entry string                     `json:"entry"`
	Nodes map[string]RuntimeRuleNode `json:"nodes"`
}

// RuntimeRuleNode contains the typed runtime configuration and compiled exits
// for one graph node.
type RuntimeRuleNode struct {
	Type   RuleNodeType      `json:"type"`
	Config any               `json:"config"`
	Next   map[string]string `json:"next,omitempty"`
}

// CompileRuleGraph removes editor-only fields and compiles edges into per-node
// handle lookups. Callers should validate the graph before compiling it.
func CompileRuleGraph(graph RuleGraph) (RuntimeRuleGraph, error) {
	runtime := RuntimeRuleGraph{Nodes: make(map[string]RuntimeRuleNode, len(graph.Nodes))}
	for _, node := range graph.Nodes {
		config, err := compileRuleNodeConfig(node)
		if err != nil {
			return RuntimeRuleGraph{}, fmt.Errorf("unable to compile configuration for node %s: %w", node.ID, err)
		}
		if node.Type == RuleNodeStart {
			if runtime.Entry != "" {
				return RuntimeRuleGraph{}, errors.New("rule graph contains multiple start nodes")
			}
			runtime.Entry = node.ID
		}
		runtime.Nodes[node.ID] = RuntimeRuleNode{Type: node.Type, Config: config}
	}
	if runtime.Entry == "" {
		return RuntimeRuleGraph{}, errors.New("rule graph is missing a start node")
	}
	for _, edge := range graph.Edges {
		node, ok := runtime.Nodes[edge.Source]
		if !ok {
			return RuntimeRuleGraph{}, fmt.Errorf("edge %s references missing source node %s", edge.ID, edge.Source)
		}
		if _, ok := runtime.Nodes[edge.Target]; !ok {
			return RuntimeRuleGraph{}, fmt.Errorf("edge %s references missing target node %s", edge.ID, edge.Target)
		}
		if node.Next == nil {
			node.Next = make(map[string]string)
		}
		if _, exists := node.Next[edge.SourceHandle]; exists {
			return RuntimeRuleGraph{}, fmt.Errorf("node %s output %s is connected to multiple targets", edge.Source, edge.SourceHandle)
		}
		node.Next[edge.SourceHandle] = edge.Target
		runtime.Nodes[edge.Source] = node
	}
	return runtime, nil
}

func compileRuleNodeConfig(node RuleNode) (any, error) {
	switch node.Type {
	case RuleNodeStart, RuleNodeAllow:
		var config struct{}
		return config, decodeStrictConfig(node.Config, &config)
	case RuleNodeIPMatch:
		var config IPMatchConfig
		if err := decodeStrictConfig(node.Config, &config); err != nil {
			return nil, err
		}
		config.IPs = sortedUnique(config.IPs)
		config.CIDRs = sortedUnique(config.CIDRs)
		config.IPGroupIDs = sortedUnique(config.IPGroupIDs)
		return config, nil
	case RuleNodeGeoMatch:
		var config GeoMatchConfig
		if err := decodeStrictConfig(node.Config, &config); err != nil {
			return nil, err
		}
		config.Countries = sortedUnique(config.Countries)
		config.Regions = sortedUnique(config.Regions)
		return config, nil
	case RuleNodePoW:
		var config PoWNodeConfig
		return config, decodeStrictConfig(node.Config, &config)
	case RuleNodeUACheck:
		var config UACheckConfig
		if err := decodeStrictConfig(node.Config, &config); err != nil {
			return nil, err
		}
		config.Browsers = sortedUnique(config.Browsers)
		config.OperatingSystems = sortedUnique(config.OperatingSystems)
		patterns := make([]string, 0, len(config.CustomUAPatterns))
		for _, pattern := range config.CustomUAPatterns {
			compiled, err := compileEdgeRegex(
				pattern,
				whitelistRegexBudget,
				fmt.Errorf("invalid custom User-Agent pattern: %s", pattern),
				fmt.Errorf("custom User-Agent pattern is too complex: %s", pattern),
			)
			if err != nil {
				return nil, err
			}
			patterns = append(patterns, compiled)
		}
		config.CustomUAPatterns = sortedUnique(patterns)
		if config.MatchMode == "" {
			config.MatchMode = UACheckMatchModeOr
		}
		return config, nil
	case RuleNodeSecurityCheck:
		var config SecurityCheckConfig
		return config, decodeStrictConfig(node.Config, &config)
	case RuleNodeBlock:
		var config BlockNodeConfig
		return config, decodeStrictConfig(node.Config, &config)
	default:
		return nil, fmt.Errorf("unknown node type %s", node.Type)
	}
}

// ReferencedIPGroupIDs returns the unique, sorted IP group IDs referenced by
// decodable IP match nodes. Graph validation reports malformed configurations.
func ReferencedIPGroupIDs(graph RuleGraph) []uint {
	ids := make([]uint, 0)
	for _, node := range graph.Nodes {
		if node.Type != RuleNodeIPMatch {
			continue
		}
		var config IPMatchConfig
		if err := decodeStrictConfig(node.Config, &config); err == nil {
			ids = append(ids, config.IPGroupIDs...)
		}
	}
	return sortedUnique(ids)
}

func sortedUnique[T cmp.Ordered](values []T) []T {
	result := slices.Clone(values)
	slices.Sort(result)
	return slices.Compact(result)
}
