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
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

const (
	maxRuleGraphNodes         = 128
	maxRuleGraphEdges         = 256
	maxRuleGraphBytes         = 256 * 1024
	maxUACustomPatterns       = 32
	maxUACustomPatternBytes   = 256
	maxWAFBlockBodyBytes      = 16 * 1024
	minPoWSessionTTLSeconds   = 60
	minPoWChallengeTTLSeconds = 30
	powAlgorithmFast          = "fast"
	powAlgorithmSlow          = "slow"
)

var (
	countryCodePattern = regexp.MustCompile(`^[A-Z]{2}$`)
	regionCodePattern  = regexp.MustCompile(`^[A-Z]{2}-[A-Z0-9]{1,3}$`)
)

// ValidateRuleGraph validates graph structure, node configuration, references,
// reachability, and termination before compilation.
func ValidateRuleGraph(ctx context.Context, graph RuleGraph, ipGroupExists func(context.Context, uint) (bool, error)) error {
	return validateRuleGraph(graph, func(nodeID string, id uint) error {
		return validateIPGroupReference(ctx, nodeID, id, ipGroupExists)
	})
}

// visitIPGroup handles structurally valid references. Edits check them immediately;
// publication collects all references for one bulk lookup before emitting the snapshot.
func validateRuleGraph(graph RuleGraph, visitIPGroup func(string, uint) error) error {
	if err := validateRuleGraphLimits(graph); err != nil {
		return err
	}
	nodes, startID, err := validateRuleGraphNodes(graph.Nodes, visitIPGroup)
	if err != nil {
		return err
	}
	outgoing, incoming, handleTargets, err := validateRuleGraphEdges(nodes, graph.Edges)
	if err != nil {
		return err
	}
	if hasRuleGraphCycle(nodes, outgoing, incoming) {
		return errors.New("rule graph must not contain cycles")
	}
	if err := validateRequiredHandles(graph.Nodes, handleTargets); err != nil {
		return err
	}
	if err := validateRuleGraphConnectivity(graph.Nodes, startID, outgoing, incoming); err != nil {
		return err
	}
	return validateTerminalPaths(graph.Nodes, outgoing)
}

func validateRuleGraphLimits(graph RuleGraph) error {
	if graph.SchemaVersion != RuleGraphSchemaVersion {
		return fmt.Errorf("rule graph schema_version must be %d", RuleGraphSchemaVersion)
	}
	if len(graph.Nodes) > maxRuleGraphNodes {
		return fmt.Errorf("rule graph must not contain more than %d nodes", maxRuleGraphNodes)
	}
	if len(graph.Edges) > maxRuleGraphEdges {
		return fmt.Errorf("rule graph must not contain more than %d edges", maxRuleGraphEdges)
	}
	if raw, err := json.Marshal(graph); err != nil {
		return fmt.Errorf("unable to serialize rule graph: %w", err)
	} else if len(raw) > maxRuleGraphBytes {
		return errors.New("rule graph must not exceed 256 KiB")
	}
	return nil
}

func validateRuleGraphNodes(graphNodes []RuleNode, visitIPGroup func(string, uint) error) (map[string]RuleNode, string, error) {
	nodes := make(map[string]RuleNode, len(graphNodes))
	startCount, allowCount, startID := 0, 0, ""
	for _, node := range graphNodes {
		if strings.TrimSpace(node.ID) == "" {
			return nil, "", errors.New("node ID must not be empty")
		}
		if _, exists := nodes[node.ID]; exists {
			return nil, "", fmt.Errorf("duplicate node ID %s", node.ID)
		}
		nodes[node.ID] = node
		switch node.Type {
		case RuleNodeStart:
			startCount++
			startID = node.ID
		case RuleNodeAllow:
			allowCount++
		case RuleNodeBlock, RuleNodeIPMatch, RuleNodeGeoMatch, RuleNodePoW, RuleNodeUACheck, RuleNodeSecurityCheck:
		default:
			return nil, "", fmt.Errorf("node %s has unknown type %s", node.ID, node.Type)
		}
		if err := validateRuleNodeConfig(node, visitIPGroup); err != nil {
			return nil, "", err
		}
	}
	if startCount != 1 {
		return nil, "", errors.New("rule graph must contain exactly one start node")
	}
	if allowCount != 1 {
		return nil, "", errors.New("rule graph must contain exactly one allow node")
	}
	return nodes, startID, nil
}

func validateRuleGraphEdges(nodes map[string]RuleNode, graphEdges []RuleEdge) (map[string][]RuleEdge, map[string]int, map[string]int, error) {
	edgeIDs := make(map[string]struct{}, len(graphEdges))
	outgoing := make(map[string][]RuleEdge)
	incoming := make(map[string]int)
	handleTargets := make(map[string]int)
	for _, edge := range graphEdges {
		if strings.TrimSpace(edge.ID) == "" {
			return nil, nil, nil, errors.New("edge ID must not be empty")
		}
		if _, exists := edgeIDs[edge.ID]; exists {
			return nil, nil, nil, fmt.Errorf("duplicate edge ID %s", edge.ID)
		}
		edgeIDs[edge.ID] = struct{}{}
		source, ok := nodes[edge.Source]
		if !ok {
			return nil, nil, nil, fmt.Errorf("edge %s references missing source node %s", edge.ID, edge.Source)
		}
		if _, ok := nodes[edge.Target]; !ok {
			return nil, nil, nil, fmt.Errorf("edge %s references missing target node %s", edge.ID, edge.Target)
		}
		if !validSourceHandle(source.Type, edge.SourceHandle) {
			return nil, nil, nil, fmt.Errorf("edge %s source port %s is not valid for node %s", edge.ID, edge.SourceHandle, edge.Source)
		}
		key := edge.Source + "\x00" + edge.SourceHandle
		handleTargets[key]++
		if handleTargets[key] > 1 {
			return nil, nil, nil, fmt.Errorf("node %s output %s is connected to multiple targets", edge.Source, edge.SourceHandle)
		}
		outgoing[edge.Source] = append(outgoing[edge.Source], edge)
		incoming[edge.Target]++
	}
	return outgoing, incoming, handleTargets, nil
}

func validateRequiredHandles(nodes []RuleNode, handleTargets map[string]int) error {
	for _, node := range nodes {
		for _, handle := range requiredHandles(node.Type) {
			if handleTargets[node.ID+"\x00"+handle] == 0 {
				return fmt.Errorf("node %s output %s is not connected", node.ID, handle)
			}
		}
	}
	return nil
}

func validateRuleGraphConnectivity(nodes []RuleNode, startID string, outgoing map[string][]RuleEdge, incoming map[string]int) error {
	reachable := walkRuleGraph(startID, outgoing)
	for _, node := range nodes {
		if !reachable[node.ID] {
			return fmt.Errorf("node %s is not reachable from the start node", node.ID)
		}
	}
	for _, node := range nodes {
		if node.Type == RuleNodeStart && incoming[node.ID] != 0 {
			return fmt.Errorf("start node %s must not have incoming edges", node.ID)
		}
		if node.Type != RuleNodeStart && incoming[node.ID] == 0 {
			return fmt.Errorf("node %s must have at least one incoming edge", node.ID)
		}
		if (node.Type == RuleNodeAllow || node.Type == RuleNodeBlock) && len(outgoing[node.ID]) != 0 {
			return fmt.Errorf("terminal node %s must not have outgoing edges", node.ID)
		}
	}
	return nil
}

func validateRuleNodeConfig(node RuleNode, visitIPGroup func(string, uint) error) error {
	switch node.Type {
	case RuleNodeStart, RuleNodeAllow:
		return validateEmptyNodeConfig(node)
	case RuleNodeIPMatch:
		return validateIPMatchNodeConfig(node, visitIPGroup)
	case RuleNodeGeoMatch:
		return validateGeoMatchNodeConfig(node)
	case RuleNodePoW:
		return validatePoWNodeConfig(node)
	case RuleNodeUACheck:
		return validateUACheckNodeConfig(node)
	case RuleNodeSecurityCheck:
		return validateSecurityCheckNodeConfig(node)
	case RuleNodeBlock:
		return validateBlockNodeConfig(node)
	}
	return nil
}

func validateEmptyNodeConfig(node RuleNode) error {
	var cfg struct{}
	return decodeNodeConfig(node, &cfg)
}

func validateIPMatchNodeConfig(node RuleNode, visitIPGroup func(string, uint) error) error {
	var cfg IPMatchConfig
	if err := decodeNodeConfig(node, &cfg); err != nil {
		return err
	}
	for _, raw := range cfg.IPs {
		if _, err := netip.ParseAddr(raw); err != nil {
			return fmt.Errorf("node %s contains invalid IP %s", node.ID, raw)
		}
	}
	for _, raw := range cfg.CIDRs {
		if _, err := netip.ParsePrefix(raw); err != nil {
			return fmt.Errorf("node %s contains invalid CIDR %s", node.ID, raw)
		}
	}
	for _, id := range cfg.IPGroupIDs {
		if id == 0 {
			return fmt.Errorf("node %s references an invalid IP group ID", node.ID)
		}
		if err := visitIPGroup(node.ID, id); err != nil {
			return err
		}
	}
	return nil
}

func validateIPGroupReference(ctx context.Context, nodeID string, id uint, exists func(context.Context, uint) (bool, error)) error {
	if exists == nil {
		return fmt.Errorf("node %s cannot validate IP group %d", nodeID, id)
	}
	ok, err := exists(ctx, id)
	if err != nil {
		return fmt.Errorf("node %s failed to validate IP group %d: %w", nodeID, id, err)
	}
	if !ok {
		return fmt.Errorf("node %s references missing IP group %d", nodeID, id)
	}
	return nil
}

func validateGeoMatchNodeConfig(node RuleNode) error {
	var cfg GeoMatchConfig
	if err := decodeNodeConfig(node, &cfg); err != nil {
		return err
	}
	for _, code := range cfg.Countries {
		if !countryCodePattern.MatchString(code) {
			return fmt.Errorf("node %s contains invalid country code %s", node.ID, code)
		}
	}
	for _, code := range cfg.Regions {
		if !regionCodePattern.MatchString(code) {
			return fmt.Errorf("node %s contains invalid region code %s", node.ID, code)
		}
	}
	return nil
}

func validatePoWNodeConfig(node RuleNode) error {
	var cfg PoWNodeConfig
	if err := decodeNodeConfig(node, &cfg); err != nil {
		return err
	}
	if cfg.Difficulty < 1 || cfg.Difficulty > 16 {
		return fmt.Errorf("PoW difficulty for node %s must be between 1 and 16", node.ID)
	}
	if cfg.Algorithm != powAlgorithmFast && cfg.Algorithm != powAlgorithmSlow {
		return fmt.Errorf("PoW algorithm for node %s must be fast or slow", node.ID)
	}
	if cfg.SessionTTL < minPoWSessionTTLSeconds {
		return fmt.Errorf("PoW session TTL for node %s must be at least 60 seconds", node.ID)
	}
	if cfg.ChallengeTTL < minPoWChallengeTTLSeconds {
		return fmt.Errorf("PoW challenge TTL for node %s must be at least 30 seconds", node.ID)
	}
	return nil
}

func validateBlockNodeConfig(node RuleNode) error {
	var cfg BlockNodeConfig
	if err := decodeNodeConfig(node, &cfg); err != nil {
		return err
	}
	if cfg.StatusCode < 400 || cfg.StatusCode > 599 {
		return fmt.Errorf("block status code for node %s must be between 400 and 599", node.ID)
	}
	if len([]byte(cfg.ResponseBody)) > maxWAFBlockBodyBytes {
		return fmt.Errorf("block response body for node %s must not exceed %d bytes", node.ID, maxWAFBlockBodyBytes)
	}
	return nil
}

func validateUACheckNodeConfig(node RuleNode) error {
	var cfg UACheckConfig
	if err := decodeNodeConfig(node, &cfg); err != nil {
		return err
	}
	mode := cfg.MatchMode
	if mode == "" {
		mode = UACheckMatchModeOr
	}
	if mode != UACheckMatchModeAnd && mode != UACheckMatchModeOr {
		return fmt.Errorf("match mode for node %s must be and or or", node.ID)
	}
	for _, label := range cfg.Browsers {
		if !uaBrowserLabels[label] {
			return fmt.Errorf("node %s contains invalid browser tag %s", node.ID, label)
		}
	}
	for _, label := range cfg.OperatingSystems {
		if !uaOSLabels[label] {
			return fmt.Errorf("node %s contains invalid operating system tag %s", node.ID, label)
		}
	}
	if len(cfg.CustomUAPatterns) > maxUACustomPatterns {
		return fmt.Errorf("node %s must not contain more than %d custom User-Agent patterns", node.ID, maxUACustomPatterns)
	}
	for _, pattern := range cfg.CustomUAPatterns {
		if strings.TrimSpace(pattern) == "" {
			return fmt.Errorf("custom User-Agent pattern in node %s must not be empty", node.ID)
		}
		if len(pattern) > maxUACustomPatternBytes {
			return fmt.Errorf("custom User-Agent pattern in node %s must not exceed %d bytes", node.ID, maxUACustomPatternBytes)
		}
	}
	if _, err := compileUACustomPatterns(cfg.CustomUAPatterns, node.ID); err != nil {
		return err
	}
	if cfg.BlockCustomUA && len(cfg.CustomUAPatterns) == 0 {
		return fmt.Errorf("node %s requires at least one pattern when custom User-Agent blocking is enabled", node.ID)
	}
	return nil
}

func validateSecurityCheckNodeConfig(node RuleNode) error {
	var cfg SecurityCheckConfig
	if err := decodeNodeConfig(node, &cfg); err != nil {
		return err
	}
	if cfg.AttackGroupID != nil && *cfg.AttackGroupID == 0 {
		return fmt.Errorf("node %s requires an attack protection group", node.ID)
	}
	return nil
}

var uaBrowserLabels = map[string]bool{
	"Chrome": true, "Safari": true, "Firefox": true, "Edge": true, "Opera": true,
	"Chromium": true, "WeChat": true, "Postman": true, "CLI": true, "Bot": true,
	"Unknown": true, "Other": true,
}

var uaOSLabels = map[string]bool{
	"Android": true, "iOS": true, "Windows": true, "macOS": true, "Chrome OS": true,
	"Linux": true, "Bot": true, "Unknown": true, "Other": true,
}

func decodeNodeConfig(node RuleNode, dst any) error {
	if err := decodeStrictConfig(node.Config, dst); err != nil {
		return fmt.Errorf("invalid configuration for node %s: %w", node.ID, err)
	}
	return nil
}

func decodeStrictConfig(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return errors.New("configuration must not be null")
	}
	if len(trimmed) == 0 {
		raw = json.RawMessage(`{}`)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("configuration contains an additional JSON value")
	}
	return nil
}

func validSourceHandle(t RuleNodeType, handle string) bool {
	return slices.Contains(requiredHandles(t), handle)
}
func requiredHandles(t RuleNodeType) []string {
	switch t {
	case RuleNodeStart, RuleNodePoW:
		return []string{"next"}
	case RuleNodeIPMatch, RuleNodeGeoMatch, RuleNodeUACheck, RuleNodeSecurityCheck:
		return []string{"true", "false"}
	case RuleNodeAllow, RuleNodeBlock:
		return nil
	default:
		return nil
	}
}
func walkRuleGraph(start string, outgoing map[string][]RuleEdge) map[string]bool {
	seen := map[string]bool{}
	stack := []string{start}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, edge := range outgoing[id] {
			stack = append(stack, edge.Target)
		}
	}
	return seen
}
func hasRuleGraphCycle(nodes map[string]RuleNode, outgoing map[string][]RuleEdge, incoming map[string]int) bool {
	degree := make(map[string]int, len(nodes))
	queue := []string{}
	for id := range nodes {
		degree[id] = incoming[id]
		if degree[id] == 0 {
			queue = append(queue, id)
		}
	}
	visited := 0
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		visited++
		for _, edge := range outgoing[id] {
			degree[edge.Target]--
			if degree[edge.Target] == 0 {
				queue = append(queue, edge.Target)
			}
		}
	}
	return visited != len(nodes)
}
func validateTerminalPaths(nodes []RuleNode, outgoing map[string][]RuleEdge) error {
	reverse := map[string][]string{}
	stack := []string{}
	for _, node := range nodes {
		if node.Type == RuleNodeAllow || node.Type == RuleNodeBlock {
			stack = append(stack, node.ID)
		}
		for _, edge := range outgoing[node.ID] {
			reverse[edge.Target] = append(reverse[edge.Target], node.ID)
		}
	}
	terminating := map[string]bool{}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if terminating[id] {
			continue
		}
		terminating[id] = true
		stack = append(stack, reverse[id]...)
	}
	for _, node := range nodes {
		if !terminating[node.ID] {
			return fmt.Errorf("node %s has no path to a terminal node", node.ID)
		}
	}
	return nil
}
