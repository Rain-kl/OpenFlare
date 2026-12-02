// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package smartdns

import (
	"encoding/json"
	"net/http"
	"strings"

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
		return nil, newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	if err := validateJDMDocument(&doc); err != nil {
		return nil, err
	}
	jdmDocumentCache.Set(jdmJSON, &doc)
	return &doc, nil
}

func validateJDMDocument(doc *JDMDocument) error {
	if doc == nil || len(doc.Nodes) < minJDMDocumentNodes {
		return newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	byID, inputID, outputID, err := validateJDMNodes(doc.Nodes)
	if err != nil {
		return err
	}
	return validateJDMGraphDAG(doc, byID, inputID, outputID)
}

func validateJDMNodes(nodes []JDMNode) (map[string]JDMNode, string, string, error) {
	byID := make(map[string]JDMNode, len(nodes))
	inputID := ""
	outputID := ""
	for _, n := range nodes {
		if n.ID == "" {
			return nil, "", "", newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
		}
		if _, dup := byID[n.ID]; dup {
			return nil, "", "", newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
		}
		byID[n.ID] = n
		var err error
		inputID, outputID, err = validateSingleJDMNode(n, inputID, outputID)
		if err != nil {
			return nil, "", "", err
		}
	}
	if inputID == "" || outputID == "" {
		return nil, "", "", newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	return byID, inputID, outputID, nil
}

func validateSingleJDMNode(n JDMNode, inputID, outputID string) (string, string, error) {
	switch n.Type {
	case jdmNodeInput:
		if inputID != "" {
			return "", "", newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
		}
		return n.ID, outputID, nil
	case jdmNodeOutput:
		if outputID != "" {
			return "", "", newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
		}
		return inputID, n.ID, nil
	case jdmNodeSwitch:
		return inputID, outputID, validateJDMSwitchNode(n.Content)
	case jdmNodeExpression:
		return inputID, outputID, validateJDMExpressionNode(n.Content)
	default:
		return "", "", newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
}

func validateJDMSwitchNode(content any) error {
	sw, err := parseSwitchContent(content)
	if err != nil || len(sw.Statements) == 0 {
		return newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	for _, st := range sw.Statements {
		if st.ID == "" {
			return newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
		}
		if strings.TrimSpace(st.Condition) != "" {
			if _, tokErr := parseConditionTokens(st.Condition); tokErr != nil {
				return newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
			}
		}
	}
	return nil
}

func validateJDMExpressionNode(content any) error {
	ex, err := parseExpressionContent(content)
	if err != nil {
		return newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	for _, item := range ex.Expressions {
		if strings.TrimSpace(item.Key) == "" {
			return newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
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
			return newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
		}
		if src.Type == jdmNodeOutput || e.TargetID == inputID {
			return newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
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
		return newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	return nil
}
