// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var hostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// A computed property on the client object could read ip_family indirectly.
func dependsOnFamily(condition string) bool {
	tokens, err := parseConditionTokens(condition)
	if err != nil {
		return true
	}
	for _, token := range tokens {
		if token.kind != tokKindIdent {
			continue
		}
		switch token.val {
		case "client", "client.ip_family", "qtype":
			return true
		}
	}
	return false
}

func canonicalAlias(raw string) (string, error) {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if len(host) <= 253 && strings.Contains(host, ".") && net.ParseIP(host) == nil {
		valid := true
		for _, label := range strings.Split(host, ".") {
			if !hostLabel.MatchString(label) {
				valid = false
				break
			}
		}
		if valid {
			return host, nil
		}
	}
	return "", newDomainError(http.StatusBadRequest, "Invalid CNAME hostname")
}

func (doc *JDMDocument) aliases() []string {
	var targets []string
	if doc.Request != nil {
		for _, pool := range doc.Request.Pools {
			if pool.CNAME != nil {
				targets = append(targets, *pool.CNAME)
			}
		}
	}
	return targets
}

// AliasTargets returns only validated static targets, never arbitrary expression text.
func AliasTargets(jdm string) []string {
	if jdm == "" || jdm == "{}" {
		return nil
	}
	doc, err := ValidateJDMJSON(jdm)
	if err != nil {
		return nil
	}
	return doc.aliases()
}

func normalizeAliasPools(pools []BranchRouting) (bool, error) {
	hasAliases := false
	for i := range pools {
		pool := &pools[i]
		if pool.CNAME == nil {
			continue
		}
		target, err := canonicalAlias(*pool.CNAME)
		if err != nil {
			return false, err
		}
		pool.CNAME = &target
		if pool.NoData || pool.Backup != nil || pool.Primary.Exclude != nil || hasBackupInclusion(pool.Primary) {
			return false, newDomainError(http.StatusBadRequest, "CNAME cannot include node pools or NODATA")
		}
		hasAliases = true
	}
	return hasAliases, nil
}

func validateAliasPaths(doc *JDMDocument) error {
	var pools []BranchRouting
	if doc.Request != nil {
		pools = doc.Request.Pools
	}
	hasAliases, err := normalizeAliasPools(pools)
	if err != nil {
		return err
	}
	nodes, out, _ := indexJDMGraph(doc)
	var pending []string
	for _, node := range doc.Nodes {
		if node.Type != jdmNodeExpression {
			continue
		}
		expr, err := parseExpressionContent(node.Content)
		if err != nil {
			return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
		isAlias, err := validateRoutingExpressions(node.ID, expr.Expressions, pools, hasAliases)
		if err != nil {
			return err
		}
		if !isAlias {
			continue
		}
		if len(out[node.ID]) != 1 || nodes[out[node.ID][0].TargetID].Type != jdmNodeOutput {
			return newDomainError(http.StatusBadRequest, node.ID+": connect CNAME directly to output")
		}
		if err := validateAliasFields(node.ID, expr.Expressions); err != nil {
			return err
		}
		pending = append(pending, node.ID)
	}
	if len(pending) == 0 {
		return nil
	}
	return validateAliasConditions(nodes, doc.Edges, pending)
}

func validateRoutingExpressions(id string, items []JDMExpressionItem, pools []BranchRouting, hasAliases bool) (bool, error) {
	isAlias := false
	for _, item := range items {
		if item.Key != jdmKeyRouting {
			if strings.HasPrefix(item.Key, "routing.") || strings.HasPrefix(item.Key, "routing[") ||
				(hasAliases && (strings.HasPrefix(item.Key, "pools.") || item.Key == "pools")) {
				return false, newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
			}
			continue
		}
		index, err := strconv.Atoi(strings.TrimPrefix(item.Value, "pools.r"))
		if err != nil || item.Value != "pools.r"+strconv.Itoa(index) || index < 0 || index >= len(pools) {
			return false, newDomainError(http.StatusBadRequest, id+": routing must reference a fixed SmartDNS pool")
		}
		if pools[index].CNAME != nil {
			isAlias = true
		}
	}
	return isAlias, nil
}

func validateAliasFields(id string, items []JDMExpressionItem) error {
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item.Key] || (item.Key != jdmKeyTTL && item.Key != jdmKeyMode && item.Key != jdmKeyRouting) {
			return newDomainError(http.StatusBadRequest, id+": CNAME accepts only a target and TTL")
		}
		seen[item.Key] = true
		if item.Key == jdmKeyTTL {
			ttl, err := strconv.Atoi(item.Value)
			if err != nil || validateAnswerSettings(nil, &ttl) != nil {
				return newDomainError(http.StatusBadRequest, errPolicyTTLInvalid)
			}
		}
	}
	return nil
}

// An alias can depend on every preceding case of a first-match switch, including
// cases on the way to its default. Later cases cannot affect the selected alias.
func validateAliasConditions(nodes map[string]JDMNode, edges []JDMEdge, pending []string) error {
	incoming := make(map[string][]JDMEdge)
	for _, e := range edges {
		incoming[e.TargetID] = append(incoming[e.TargetID], e)
	}
	visited := map[string]bool{}
	for len(pending) > 0 {
		id := pending[0]
		pending = pending[1:]
		if visited[id] {
			continue
		}
		visited[id] = true
		for _, e := range incoming[id] {
			parent := nodes[e.SourceID]
			if parent.Type == jdmNodeInput {
				continue
			}
			if parent.Type != jdmNodeSwitch {
				return newDomainError(http.StatusBadRequest, id+": CNAME must follow conditions only")
			}
			sw, err := parseSwitchContent(parent.Content)
			if err != nil {
				return newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
			}
			for _, st := range sw.Statements {
				if dependsOnFamily(st.Condition) {
					return newDomainError(http.StatusBadRequest, parent.ID+"/"+st.ID+": choose CNAME before branching on qtype or client.ip_family")
				}
				if st.ID == e.SourceHandle {
					break
				}
			}
			pending = append(pending, parent.ID)
		}
	}
	return nil
}

// AliasCheck validates the prospective policy against current bindings and workers.
type AliasCheck func(ctx context.Context, policyID uint, targets []string) error

func checkPublication(ctx context.Context, id uint, jdm string, enabled bool, check AliasCheck) error {
	if !enabled {
		return nil
	}
	targets := AliasTargets(jdm)
	if len(targets) == 0 {
		return nil
	}
	if check == nil {
		return newDomainError(http.StatusConflict, "Cannot verify SmartDNS CNAME support")
	}
	return check(ctx, id, targets)
}
