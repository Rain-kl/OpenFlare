// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package smartdns

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/model"
)

// EvaluateJDM evaluates a compiled JDM document against an EvalContext, returning resolved policy parameters.
func EvaluateJDM(jdmJSON string, base PolicyDecision, ctx EvalContext) (PolicyDecision, error) {
	doc, err := ValidateJDMJSON(jdmJSON)
	if err != nil {
		return base, err
	}
	byID, outEdges, inputID := indexJDMGraph(doc)
	setJDMRequestValues(&ctx, doc.Request)

	res := base
	queue := []string{inputID}
	visitedOrder := make([]string, 0, len(doc.Nodes))

	for len(queue) > 0 {
		currID := queue[0]
		queue = queue[1:]
		node, ok := byID[currID]
		if !ok {
			continue
		}
		visitedOrder = append(visitedOrder, node.ID)

		if node.Type == jdmNodeOutput {
			res.MatchedNodes = visitedOrder
			return res, nil
		}
		var stepErr error
		queue, stepErr = stepJDMNode(node, outEdges[node.ID], queue, &res, ctx, doc.Request)
		if stepErr != nil {
			return res, stepErr
		}
	}
	if doc.Request != nil {
		return base, fmt.Errorf("SmartDNS decision did not reach an output")
	}
	res.MatchedNodes = visitedOrder
	return res, nil
}

func setJDMRequestValues(ctx *EvalContext, request *JDMRequestFields) {
	if request == nil {
		return
	}
	if request.PreciseClient {
		if addr, err := netip.ParseAddr(ctx.ClientIP); err == nil {
			addr = addr.Unmap()
			bits := addr.BitLen()
			if ctx.ECSSourceBits != nil {
				bits = min(bits, int(*ctx.ECSSourceBits))
			}
			ctx.ipBits = addressBits(addr, bits)
		}
	}
	if len(request.Strings)+len(request.locations) == 0 {
		return
	}
	ctx.requestValues = make(map[string]string, len(request.Strings)+len(request.TimeZones))
	for idx, value := range request.Strings {
		ctx.requestValues[fmt.Sprintf("arguments.s%d", idx)] = value
	}
	for idx, location := range request.locations {
		now := ctx.Now.In(location)
		ctx.requestValues[fmt.Sprintf("clock.t%d", idx)] = strconv.Itoa(now.Hour()*minutesPerHour + now.Minute())
	}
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

func stepJDMNode(
	node JDMNode,
	edges []JDMEdge,
	queue []string,
	res *PolicyDecision,
	ctx EvalContext,
	request *JDMRequestFields,
) ([]string, error) {
	switch node.Type {
	case jdmNodeInput:
		for _, e := range edges {
			queue = append(queue, e.TargetID)
		}
	case jdmNodeExpression:
		ex, err := parseExpressionContent(node.Content)
		if err != nil {
			return queue, err
		}
		if err := applyExpressionItems(res, ex.Expressions, request); err != nil {
			return queue, err
		}
		for _, e := range edges {
			queue = append(queue, e.TargetID)
		}
	case jdmNodeSwitch:
		return evalSwitchEdges(node, edges, queue, res, ctx)
	}
	return queue, nil
}

func evalSwitchEdges(
	node JDMNode,
	edges []JDMEdge,
	queue []string,
	res *PolicyDecision,
	ctx EvalContext,
) ([]string, error) {
	sw, err := parseSwitchContent(node.Content)
	if err != nil {
		return queue, err
	}
	matchedHandles := make(map[string]bool)
	for _, st := range sw.Statements {
		matched, evalErr := evalCondition(st.Condition, ctx)
		if evalErr != nil {
			return queue, evalErr
		}
		if !matched {
			continue
		}
		matchedHandles[st.ID] = true
		condLabel := st.Condition
		if strings.TrimSpace(condLabel) == "" {
			condLabel = "default"
		}
		res.MatchedConditions = append(res.MatchedConditions, fmt.Sprintf("%s:%s", node.ID, condLabel))
		if sw.HitPolicy == jdmHitPolicyFirst {
			break
		}
	}
	for _, e := range edges {
		if e.SourceHandle == "" || matchedHandles[e.SourceHandle] {
			queue = append(queue, e.TargetID)
		}
	}
	return queue, nil
}

func buildExpressionsFromAction(data FlowNodeData) []JDMExpressionItem {
	exps := make([]JDMExpressionItem, 0, defaultExprCap)
	mode := strings.TrimSpace(data.Mode)
	if mode == "" {
		mode = model.DNSPolicyStrategySmart
	}
	exps = append(exps, JDMExpressionItem{ID: jdmKeyMode, Key: jdmKeyMode, Value: strconv.Quote(mode)})

	if data.Weights != nil {
		exps = append(exps,
			JDMExpressionItem{ID: "w_lat", Key: jdmKeyWeightLat, Value: formatFloatExpr(data.Weights.Latency)},
			JDMExpressionItem{ID: "w_load", Key: jdmKeyWeightLoad, Value: formatFloatExpr(data.Weights.Load)},
			JDMExpressionItem{ID: "w_geo", Key: jdmKeyWeightGeo, Value: formatFloatExpr(data.Weights.Geo)},
		)
	}
	if data.UseTagWeights != nil {
		exps = append(exps, JDMExpressionItem{ID: "use_tags", Key: jdmKeyUseTags, Value: strconv.FormatBool(*data.UseTagWeights)})
	}
	if data.Filters != nil {
		if len(data.Filters.NodeIDs) > 0 {
			exps = append(exps, JDMExpressionItem{ID: "f_nodes", Key: jdmKeyFilterNodes, Value: marshalStringSliceExpr(data.Filters.NodeIDs)})
		}
		if len(data.Filters.Countries) > 0 {
			exps = append(exps, JDMExpressionItem{ID: "f_countries", Key: jdmKeyFilterCtry, Value: marshalStringSliceExpr(data.Filters.Countries)})
		}
		if len(data.Filters.Tags) > 0 {
			exps = append(exps, JDMExpressionItem{ID: "f_tags", Key: jdmKeyFilterTags, Value: marshalStringSliceExpr(data.Filters.Tags)})
		}
	}
	if data.MaxAnswers != nil && *data.MaxAnswers > 0 {
		exps = append(exps, JDMExpressionItem{ID: jdmKeyMaxAnswers, Key: jdmKeyMaxAnswers, Value: strconv.Itoa(*data.MaxAnswers)})
	}
	if data.TTL != nil && *data.TTL > 0 {
		exps = append(exps, JDMExpressionItem{ID: jdmKeyTTL, Key: jdmKeyTTL, Value: strconv.Itoa(*data.TTL)})
	}
	return exps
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

func applyExpressionItems(res *PolicyDecision, items []JDMExpressionItem, request *JDMRequestFields) error {
	for _, item := range items {
		key, value := strings.TrimSpace(item.Key), strings.TrimSpace(item.Value)
		if key == jdmKeyRouting {
			index, err := strconv.Atoi(strings.TrimPrefix(value, "pools.r"))
			if !strings.HasPrefix(value, "pools.r") || request == nil || err != nil || index < 0 || index >= len(request.Pools) {
				return fmt.Errorf("invalid SmartDNS routing pool reference %q", value)
			}
			res.Routing = &request.Pools[index]
			continue
		}
		applySingleExpression(res, key, value)
	}
	return nil
}

func applySingleExpression(res *PolicyDecision, key, val string) {
	if applyWeightExpression(res, key, val) || applyFilterExpression(res, key, val) {
		return
	}
	switch key {
	case jdmKeyMode:
		if s, ok := parseJSONOrQuotedString(val); ok && (s == model.DNSPolicyStrategySmart || s == model.DNSPolicyStrategyLoadBalance) {
			res.Mode = s
		}
	case jdmKeyUseTags:
		if b, err := strconv.ParseBool(val); err == nil {
			res.UseTagWeights = b
		}
	case jdmKeyMaxAnswers:
		if n, err := strconv.Atoi(val); err == nil && n >= minPolicyMaxAnswers && n <= maxPolicyMaxAnswers {
			res.MaxAnswers = n
		}
	case jdmKeyTTL:
		if n, err := strconv.Atoi(val); err == nil && n >= minPolicyTTL && n <= maxPolicyTTL {
			res.TTL = n
			res.explicitTTL = true
		}
	}
}

func applyWeightExpression(res *PolicyDecision, key, val string) bool {
	var target *float64
	switch key {
	case jdmKeyWeightLat:
		target = &res.Weights.Latency
	case jdmKeyWeightLoad:
		target = &res.Weights.Load
	case jdmKeyWeightGeo:
		target = &res.Weights.Geo
	default:
		return false
	}
	if f, err := strconv.ParseFloat(val, 64); err == nil && f >= 0 {
		*target = f
	}
	return true
}

func applyFilterExpression(res *PolicyDecision, key, val string) bool {
	var target *[]string
	switch key {
	case jdmKeyFilterNodes:
		target = &res.Filters.NodeIDs
	case jdmKeyFilterCtry:
		target = &res.Filters.Countries
	case jdmKeyFilterTags:
		target = &res.Filters.Tags
	default:
		return false
	}
	if slice, ok := parseStringSliceLiteral(val); ok {
		*target = slice
	}
	return true
}

func parseJSONOrQuotedString(raw string) (string, bool) {
	var s string
	if err := json.Unmarshal([]byte(raw), &s); err == nil {
		return s, true
	}
	if len(raw) >= minQuotedStringLen && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return raw[1 : len(raw)-1], true
	}
	return raw, raw != ""
}

func parseStringSliceLiteral(raw string) ([]string, bool) {
	norm := strings.ReplaceAll(raw, "'", "\"")
	var out []string
	if err := json.Unmarshal([]byte(norm), &out); err != nil {
		return nil, false
	}
	return out, true
}

// Condition tokenizer & recursive-descent evaluator for Zen subset:
// identifiers (client.country, client.region, client.asn, client.ip_family, domain, qtype),
// operators (==, !=, in, contains, &&, ||, !, and, or), literals ("...", '...', numbers, [...]).
