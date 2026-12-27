// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/pkg/cache/ram"
)

// jdmDocumentCache keeps validated, immutable JDM documents so DNS query paths
// do not re-parse and re-validate the same policy graph on every request.
var jdmDocumentCache = ram.MustNew[string, *JDMDocument](ram.Options{MaximumSize: 256})

// ValidateJDMJSON parses and validates a JDM JSON string (structural, acyclic, valid switch/expression payloads).
func ValidateJDMJSON(jdmJSON string) (*JDMDocument, error) {
	if cached, ok := jdmDocumentCache.GetIfPresent(jdmJSON); ok {
		return cached, nil
	}
	var doc JDMDocument
	if err := json.Unmarshal([]byte(jdmJSON), &doc); err != nil {
		return nil, newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	if err := validateJDMDocument(&doc); err != nil {
		return nil, err
	}
	jdmDocumentCache.Set(jdmJSON, &doc)
	return &doc, nil
}

func validateJDMDocument(doc *JDMDocument) error {
	if doc == nil || len(doc.Nodes) < minJDMDocumentNodes {
		return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	byID, inputID, outputID, err := validateJDMNodes(doc.Nodes)
	if err != nil {
		return err
	}
	if err := validateJDMGraphDAG(doc, byID, inputID, outputID); err != nil {
		return err
	}
	if doc.Request != nil {
		if err := validateJDMRequestFields(doc.Request); err != nil {
			return err
		}
		if err := validateSinglePathFlow(doc, inputID); err != nil {
			return err
		}
	}
	return validateAliasPaths(doc)
}

func validateJDMRequestFields(request *JDMRequestFields) error {
	if request.IPv4Scope < 0 || request.IPv4Scope > net.IPv4len*8 ||
		request.IPv6Scope < 0 || request.IPv6Scope > net.IPv6len*8 {
		return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	request.locations = make([]*time.Location, 0, len(request.TimeZones))
	for _, zone := range request.TimeZones {
		location, err := time.LoadLocation(zone)
		if err != nil || zone == "" || zone == "Local" {
			return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
		request.locations = append(request.locations, location)
	}
	for _, routing := range request.Pools {
		backup := routing.Backup
		if backup == nil {
			continue
		}
		if err := validateAnswerSettings(backup.MaxAnswers, backup.TTL); err != nil {
			return err
		}
		if !hasBackupInclusion(backup.Filters) {
			return newDomainError(http.StatusBadRequest, "SmartDNS backup pool requires an included node, country, or tag")
		}
	}
	return nil
}

func validateSinglePathFlow(doc *JDMDocument, inputID string) error {
	nodes, edges, _ := indexJDMGraph(doc)
	visited := make(map[string]bool, len(doc.Nodes))
	queue := []string{inputID}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if visited[id] {
			continue
		}
		visited[id] = true
		node, outgoing := nodes[id], edges[id]
		switch node.Type {
		case jdmNodeSwitch:
			content, err := parseSwitchContent(node.Content)
			if err != nil || content.HitPolicy != jdmHitPolicyFirst {
				return newDomainError(http.StatusBadRequest, "SmartDNS visual rules require first-match conditions")
			}
			if err := validateVisualBranchEdges(content.Statements, outgoing); err != nil {
				return err
			}
		case jdmNodeInput, jdmNodeExpression:
			if len(outgoing) != 1 || outgoing[0].SourceHandle != "" {
				return newDomainError(http.StatusBadRequest, "Each SmartDNS input and action must have one outgoing connection")
			}
		}
		for _, edge := range outgoing {
			queue = append(queue, edge.TargetID)
		}
	}
	return nil
}

func validateVisualBranchEdges(statements []JDMStatement, outgoing []JDMEdge) error {
	connected := make(map[string]int, len(outgoing))
	for _, edge := range outgoing {
		connected[edge.SourceHandle]++
	}
	for index, statement := range statements {
		if connected[statement.ID] != 1 {
			return newDomainError(http.StatusBadRequest, "Each SmartDNS condition branch must have one outgoing connection")
		}
		delete(connected, statement.ID)
		if (strings.TrimSpace(statement.Condition) == "") != (index == len(statements)-1) {
			return newDomainError(http.StatusBadRequest, "Place the SmartDNS default branch last")
		}
	}
	if len(connected) != 0 {
		return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	return nil
}

func hasBackupInclusion(filters PolicyFilters) bool {
	for _, values := range [][]string{filters.NodeIDs, filters.Countries, filters.Tags} {
		for _, value := range values {
			if strings.TrimSpace(value) != "" {
				return true
			}
		}
	}
	return false
}

func validateJDMNodes(nodes []JDMNode) (map[string]JDMNode, string, string, error) {
	byID := make(map[string]JDMNode, len(nodes))
	inputID := ""
	outputID := ""
	for _, n := range nodes {
		if n.ID == "" {
			return nil, "", "", newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
		if _, dup := byID[n.ID]; dup {
			return nil, "", "", newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
		byID[n.ID] = n
		var err error
		inputID, outputID, err = validateSingleJDMNode(n, inputID, outputID)
		if err != nil {
			return nil, "", "", err
		}
	}
	if inputID == "" || outputID == "" {
		return nil, "", "", newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	return byID, inputID, outputID, nil
}

func validateSingleJDMNode(n JDMNode, inputID, outputID string) (string, string, error) {
	switch n.Type {
	case jdmNodeInput:
		if inputID != "" {
			return "", "", newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
		return n.ID, outputID, nil
	case jdmNodeOutput:
		if outputID != "" {
			return "", "", newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
		return inputID, n.ID, nil
	case jdmNodeSwitch:
		return inputID, outputID, validateJDMSwitchNode(n.Content)
	case jdmNodeExpression:
		return inputID, outputID, validateJDMExpressionNode(n.Content)
	default:
		return "", "", newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
}

func validateJDMSwitchNode(content any) error {
	sw, err := parseSwitchContent(content)
	if err != nil || len(sw.Statements) == 0 {
		return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	for _, st := range sw.Statements {
		if st.ID == "" {
			return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
		if strings.TrimSpace(st.Condition) != "" {
			if _, tokErr := parseConditionTokens(st.Condition); tokErr != nil {
				return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
			}
		}
	}
	return nil
}

func validateJDMExpressionNode(content any) error {
	ex, err := parseExpressionContent(content)
	if err != nil {
		return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	for _, item := range ex.Expressions {
		if strings.TrimSpace(item.Key) == "" {
			return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
	}
	return nil
}

func validateJDMGraphDAG(doc *JDMDocument, byID map[string]JDMNode, inputID, outputID string) error {
	adj := make(map[string][]string, len(doc.Nodes))
	for _, e := range doc.Edges {
		src, okSrc := byID[e.SourceID]
		_, okDst := byID[e.TargetID]
		if !okSrc || !okDst || e.SourceID == e.TargetID {
			return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
		if src.Type == jdmNodeOutput || e.TargetID == inputID {
			return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
		adj[e.SourceID] = append(adj[e.SourceID], e.TargetID)
	}

	// Cycle detection (DFS 3-color) & reachability of outputNode from inputNode.
	state := make(map[string]int, len(doc.Nodes))
	reachedOutput := false
	var dfs func(string) bool
	dfs = func(u string) bool {
		state[u] = dfsVisiting
		if u == outputID {
			reachedOutput = true
		}
		for _, v := range adj[u] {
			if state[v] == dfsVisiting {
				return false // cycle detected
			}
			if state[v] == 0 && !dfs(v) {
				return false
			}
		}
		state[u] = dfsVisited
		return true
	}
	if !dfs(inputID) || !reachedOutput {
		return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	return nil
}

func indexJDMGraph(doc *JDMDocument) (map[string]JDMNode, map[string][]JDMEdge, string) {
	byID := make(map[string]JDMNode, len(doc.Nodes))
	outEdges := make(map[string][]JDMEdge, len(doc.Nodes))
	var inputID string
	for _, n := range doc.Nodes {
		byID[n.ID] = n
		if n.Type == jdmNodeInput {
			inputID = n.ID
		}
	}
	for _, e := range doc.Edges {
		outEdges[e.SourceID] = append(outEdges[e.SourceID], e)
	}
	return byID, outEdges, inputID
}

func parseSwitchContent(raw any) (*JDMSwitchContent, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var out JDMSwitchContent
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out.HitPolicy == "" {
		out.HitPolicy = jdmHitPolicyFirst
	}
	return &out, nil
}

func parseExpressionContent(raw any) (*JDMExpressionContent, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var out JDMExpressionContent
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
