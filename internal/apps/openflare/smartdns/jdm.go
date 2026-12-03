// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package smartdns

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/model"
)

const (
	jdmNodeInput      = "inputNode"
	jdmNodeOutput     = "outputNode"
	jdmNodeSwitch     = "switchNode"
	jdmNodeExpression = "expressionNode"

	jdmNodeIDInput       = "input"
	jdmNodeIDDefaultExpr = "expr-default"
	jdmNodeIDOutput      = "output"
	jdmHitPolicyFirst    = "first"
	jdmHitPolicyCollect  = "collect"

	jdmKeyMode         = "mode"
	jdmKeyMaxAnswers   = "max_answers"
	jdmKeyTTL          = "ttl"
	jdmKeyUseTags      = "use_tag_weights"
	jdmKeyWeightLat    = "weights.latency"
	jdmKeyWeightLoad   = "weights.load"
	jdmKeyWeightGeo    = "weights.geo"
	jdmKeyFilterNodes = "filters.node_ids"
	jdmKeyFilterCtry  = "filters.countries"
	jdmKeyFilterTags  = "filters.tags"

	tokKindIdent  = "ident"
	tokKindString = "string"
	tokKindNumber = "number"
	tokKindOp     = "op"
	tokKindLParen = "lparen"
	tokKindRParen = "rparen"
	tokKindLBrack = "lbrack"
	tokKindRBrack = "rbrack"
	tokKindComma  = "comma"

	opContains          = "contains"
	opIn                = "in"
	boolLiteralTrue     = dnsQuarantinedHeaderTrue
	boolLiteralFalse    = "false"
	minJDMDocumentNodes = 2
	minFlowGraphNodes   = 3
	defaultExprCap      = 10
	minQuotedStringLen  = 2
	dfsVisiting         = 1
	dfsVisited          = 2
	twoCharOpLen        = 2
)

var validJDMIdentifier = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// PolicyWeights configures relative weights during smart node scoring.
type PolicyWeights struct {
	Latency float64 `json:"latency"`
	Load    float64 `json:"load"`
	Geo     float64 `json:"geo"`
}

// PolicyFilters constrains candidate edge nodes before scoring.
type PolicyFilters struct {
	NodeIDs   []string `json:"node_ids"`
	Countries []string `json:"countries"`
	Tags      []string `json:"tags"`
}

// PolicyConfig represents structured policy parameters plus an optional visual flow graph.
type PolicyConfig struct {
	Mode          string        `json:"mode"`
	Weights       PolicyWeights `json:"weights"`
	UseTagWeights bool          `json:"use_tag_weights"`
	Filters       PolicyFilters `json:"filters"`
	MaxAnswers    int           `json:"max_answers,omitempty"`
	TTL           int           `json:"ttl,omitempty"`
	Graph         *FlowGraph    `json:"graph,omitempty"`
}

// FlowGraph represents the ReactFlow visual policy builder state.
type FlowGraph struct {
	Nodes []FlowNode `json:"nodes"`
	Edges []FlowEdge `json:"edges"`
}

// FlowNode is one node in the visual policy builder.
type FlowNode struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"` // input | condition | action | output
	Label    string       `json:"label"`
	Position FlowPosition `json:"position"`
	Data     FlowNodeData `json:"data"`
}

// FlowPosition stores UI canvas coordinates.
type FlowPosition struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// FlowNodeData holds typed configuration for condition/action visual nodes.
type FlowNodeData struct {
	HitPolicy     string           `json:"hit_policy,omitempty"`
	Cases         []FlowSwitchCase `json:"cases,omitempty"`
	Mode          string           `json:"mode,omitempty"`
	Weights       *PolicyWeights   `json:"weights,omitempty"`
	UseTagWeights *bool            `json:"use_tag_weights,omitempty"`
	Filters       *PolicyFilters   `json:"filters,omitempty"`
	MaxAnswers    *int             `json:"max_answers,omitempty"`
	TTL           *int             `json:"ttl,omitempty"`
}

// FlowSwitchCase describes one conditional branch in a visual condition node.
type FlowSwitchCase struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Condition string `json:"condition"`
}

// FlowEdge connects visual builder nodes (and condition case handles).
type FlowEdge struct {
	ID           string `json:"id"`
	Source       string `json:"source"`
	SourceHandle string `json:"source_handle,omitempty"`
	Target       string `json:"target"`
}

// JDMDocument follows the zen-engine 2.x BaseDecisionContent JSON wire format.
type JDMDocument struct {
	Nodes []JDMNode `json:"nodes"`
	Edges []JDMEdge `json:"edges"`
}

// JDMNode is one node inside zen-engine JDM JSON.
type JDMNode struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Type     string         `json:"type"`
	Content  any            `json:"content,omitempty"`
	Position map[string]any `json:"position,omitempty"`
}

// JDMEdge connects two JDM nodes in zen-engine JDM JSON.
type JDMEdge struct {
	ID           string `json:"id"`
	SourceID     string `json:"sourceId"`
	SourceHandle string `json:"sourceHandle,omitempty"`
	TargetID     string `json:"targetId"`
}

// JDMSwitchContent mirrors zen-engine SwitchNodeContent.
type JDMSwitchContent struct {
	HitPolicy  string         `json:"hitPolicy"`
	Statements []JDMStatement `json:"statements"`
}

// JDMStatement mirrors zen-engine SwitchStatement.
type JDMStatement struct {
	ID        string `json:"id"`
	Condition string `json:"condition"`
}

// JDMExpressionContent mirrors zen-engine ExpressionNodeContent ("key" + "value").
type JDMExpressionContent struct {
	Expressions []JDMExpressionItem `json:"expressions"`
}

// JDMExpressionItem represents a single key assignment in an expressionNode.
type JDMExpressionItem struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

// EvalContext provides client & DNS request fields into JDM condition evaluation.
type EvalContext struct {
	Country  string `json:"country"`
	Region   string `json:"region"`
	ASN      uint32 `json:"asn"`
	IPFamily string `json:"ip_family"`
	Domain   string `json:"domain"`
	QType    string `json:"qtype"`
}

// PolicyDecision is the resolved output produced by JDM evaluation before 4-stage scoring.
type PolicyDecision struct {
	Mode              string        `json:"mode"`
	Weights           PolicyWeights `json:"weights"`
	UseTagWeights     bool          `json:"use_tag_weights"`
	Filters           PolicyFilters `json:"filters"`
	MaxAnswers        int           `json:"max_answers"`
	TTL               int           `json:"ttl"`
	MatchedNodes      []string      `json:"matched_nodes"`
	MatchedConditions []string      `json:"matched_conditions"`
}

func defaultPolicyConfig(strategy string) PolicyConfig {
	mode := model.DNSPolicyStrategySmart
	weights := PolicyWeights{Latency: 0.55, Load: 0.30, Geo: 0.15}
	if strings.EqualFold(strings.TrimSpace(strategy), model.DNSPolicyStrategyLoadBalance) {
		mode = model.DNSPolicyStrategyLoadBalance
		weights = PolicyWeights{Latency: 0, Load: 1, Geo: 0}
	}
	return PolicyConfig{
		Mode:          mode,
		Weights:       weights,
		UseTagWeights: true,
		Filters: PolicyFilters{
			NodeIDs:   []string{},
			Countries: []string{},
			Tags:      []string{},
		},
	}
}

// CompilePresetJDM compiles a preset (smart / load_balance / custom default) PolicyConfig into valid zen-engine JDM JSON.
func CompilePresetJDM(strategy string, cfg PolicyConfig) (string, error) {
	if cfg.Graph != nil && len(cfg.Graph.Nodes) > 0 {
		return CompileFlowGraphToJDM(*cfg.Graph)
	}
	mode := strings.TrimSpace(cfg.Mode)
	if mode == "" {
		if strategy == model.DNSPolicyStrategyLoadBalance {
			mode = model.DNSPolicyStrategyLoadBalance
		} else {
			mode = model.DNSPolicyStrategySmart
		}
	}
	if mode != model.DNSPolicyStrategySmart && mode != model.DNSPolicyStrategyLoadBalance {
		mode = model.DNSPolicyStrategySmart
	}
	exps := buildExpressionsFromAction(FlowNodeData{
		Mode:          mode,
		Weights:       &cfg.Weights,
		UseTagWeights: &cfg.UseTagWeights,
		Filters:       &cfg.Filters,
		MaxAnswers:    intPtrIfPositive(cfg.MaxAnswers),
		TTL:           intPtrIfPositive(cfg.TTL),
	})
	doc := JDMDocument{
		Nodes: []JDMNode{
			{ID: jdmNodeIDInput, Name: "Request", Type: jdmNodeInput},
			{
				ID:      jdmNodeIDDefaultExpr,
				Name:    "Preset Policy",
				Type:    jdmNodeExpression,
				Content: JDMExpressionContent{Expressions: exps},
			},
			{ID: jdmNodeIDOutput, Name: "Decision", Type: jdmNodeOutput},
		},
		Edges: []JDMEdge{
			{ID: "e-in", SourceID: jdmNodeIDInput, TargetID: jdmNodeIDDefaultExpr},
			{ID: "e-out", SourceID: jdmNodeIDDefaultExpr, TargetID: jdmNodeIDOutput},
		},
	}
	if err := validateJDMDocument(&doc); err != nil {
		return "", err
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// CompileFlowGraphToJDM converts the frontend ReactFlow visual graph into validated zen-engine JDM JSON.
func CompileFlowGraphToJDM(graph FlowGraph) (string, error) {
	if len(graph.Nodes) < minFlowGraphNodes {
		return "", newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	doc := JDMDocument{
		Nodes: make([]JDMNode, 0, len(graph.Nodes)),
		Edges: make([]JDMEdge, 0, len(graph.Edges)),
	}
	for _, n := range graph.Nodes {
		jNode, err := compileFlowNode(n)
		if err != nil {
			return "", err
		}
		doc.Nodes = append(doc.Nodes, jNode)
	}
	for i, e := range graph.Edges {
		edgeID := strings.TrimSpace(e.ID)
		if edgeID == "" {
			edgeID = fmt.Sprintf("edge-%d", i+1)
		}
		doc.Edges = append(doc.Edges, JDMEdge{
			ID:           edgeID,
			SourceID:     strings.TrimSpace(e.Source),
			SourceHandle: strings.TrimSpace(e.SourceHandle),
			TargetID:     strings.TrimSpace(e.Target),
		})
	}
	if err := validateJDMDocument(&doc); err != nil {
		return "", err
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func compileFlowNode(n FlowNode) (JDMNode, error) {
	id := strings.TrimSpace(n.ID)
	if id == "" || !validJDMIdentifier.MatchString(id) {
		return JDMNode{}, newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	name := strings.TrimSpace(n.Label)
	if name == "" {
		name = id
	}
	jNode := JDMNode{
		ID:       id,
		Name:     name,
		Position: map[string]any{"x": n.Position.X, "y": n.Position.Y},
	}
	switch strings.ToLower(strings.TrimSpace(n.Type)) {
	case jdmNodeIDInput, "inputnode":
		jNode.Type = jdmNodeInput
	case jdmNodeIDOutput, "outputnode":
		jNode.Type = jdmNodeOutput
	case "condition", "switch", "switchnode":
		sw, err := compileSwitchFlowContent(n.Data)
		if err != nil {
			return JDMNode{}, err
		}
		jNode.Type = jdmNodeSwitch
		jNode.Content = sw
	case "action", "expression", "expressionnode":
		if maxAnswers := n.Data.MaxAnswers; maxAnswers != nil && (*maxAnswers < minPolicyMaxAnswers || *maxAnswers > maxPolicyMaxAnswers) {
			return JDMNode{}, newLogicError(http.StatusBadRequest, errPolicyMaxAnswersInvalid)
		}
		if ttl := n.Data.TTL; ttl != nil && (*ttl < minPolicyTTL || *ttl > maxPolicyTTL) {
			return JDMNode{}, newLogicError(http.StatusBadRequest, errPolicyTTLInvalid)
		}
		jNode.Type = jdmNodeExpression
		jNode.Content = JDMExpressionContent{Expressions: buildExpressionsFromAction(n.Data)}
	default:
		return JDMNode{}, newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	return jNode, nil
}

func compileSwitchFlowContent(data FlowNodeData) (JDMSwitchContent, error) {
	hitPolicy := strings.ToLower(strings.TrimSpace(data.HitPolicy))
	if hitPolicy == "" {
		hitPolicy = jdmHitPolicyFirst
	}
	if hitPolicy != jdmHitPolicyFirst && hitPolicy != jdmHitPolicyCollect {
		return JDMSwitchContent{}, newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	if len(data.Cases) == 0 {
		return JDMSwitchContent{}, newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
	}
	stmts := make([]JDMStatement, 0, len(data.Cases))
	for _, c := range data.Cases {
		cid := strings.TrimSpace(c.ID)
		if cid == "" || !validJDMIdentifier.MatchString(cid) {
			return JDMSwitchContent{}, newLogicError(http.StatusBadRequest, errPolicyGraphInvalid)
		}
		stmts = append(stmts, JDMStatement{
			ID:        cid,
			Condition: strings.TrimSpace(c.Condition),
		})
	}
	return JDMSwitchContent{HitPolicy: hitPolicy, Statements: stmts}, nil
}

func (p *condParser) parseGroupedExpr() (bool, error) {
	p.pos++
	val, err := p.parseOr()
	if err != nil {
		return false, err
	}
	closeTok, ok := p.next()
	if !ok || closeTok.kind != tokKindRParen {
		return false, fmt.Errorf("missing ')'")
	}
	return val, nil
}

func (p *condParser) parseContainsCall() (bool, error) {
	p.pos++
	if openTok, ok := p.next(); !ok || openTok.kind != tokKindLParen {
		return false, fmt.Errorf("expected '(' after contains")
	}
	aTok, ok := p.next()
	if !ok {
		return false, fmt.Errorf("expected arg1")
	}
	if commaTok, ok := p.next(); !ok || commaTok.kind != tokKindComma {
		return false, fmt.Errorf("expected ',' in contains")
	}
	bTok, ok := p.next()
	if !ok {
		return false, fmt.Errorf("expected arg2")
	}
	if closeTok, ok := p.next(); !ok || closeTok.kind != tokKindRParen {
		return false, fmt.Errorf("expected ')' after contains")
	}
	return strings.Contains(strings.ToLower(p.resolveValue(aTok)), strings.ToLower(p.resolveValue(bTok))), nil
}

func (p *condParser) parseComparisonExpr() (bool, error) {
	lhs, ok := p.next()
	if !ok {
		return false, fmt.Errorf("expected operand")
	}
	if lhs.kind == tokKindIdent && (lhs.val == boolLiteralTrue || lhs.val == boolLiteralFalse) {
		if op, hasOp := p.peek(); !hasOp || op.kind != tokKindOp {
			return lhs.val == boolLiteralTrue, nil
		}
	}
	opTok, ok := p.next()
	if !ok || opTok.kind != tokKindOp {
		return false, fmt.Errorf("expected comparison operator")
	}
	leftStr := p.resolveValue(lhs)
	switch opTok.val {
	case "==", "!=":
		return p.evalEqualityOp(leftStr, opTok.val)
	case opContains:
		rhs, ok := p.next()
		if !ok {
			return false, fmt.Errorf("expected rhs value")
		}
		return strings.Contains(strings.ToLower(leftStr), strings.ToLower(p.resolveValue(rhs))), nil
	case opIn:
		return p.evalInListOp(leftStr)
	default:
		return false, fmt.Errorf("unsupported operator %q", opTok.val)
	}
}

func (p *condParser) evalEqualityOp(leftStr, op string) (bool, error) {
	rhs, ok := p.next()
	if !ok {
		return false, fmt.Errorf("expected rhs value")
	}
	eq := strings.EqualFold(leftStr, p.resolveValue(rhs))
	if op == "!=" {
		return !eq, nil
	}
	return eq, nil
}

func (p *condParser) evalInListOp(leftStr string) (bool, error) {
	listVals, err := p.parseList()
	if err != nil {
		return false, err
	}
	for _, item := range listVals {
		if strings.EqualFold(leftStr, item) {
			return true, nil
		}
	}
	return false, nil
}

func (p *condParser) parseList() ([]string, error) {
	openTok, ok := p.next()
	if !ok || openTok.kind != tokKindLBrack {
		return nil, fmt.Errorf("expected '[' after in")
	}
	var values []string
	for {
		tok, ok := p.peek()
		if !ok {
			return nil, fmt.Errorf("unterminated '['")
		}
		if tok.kind == tokKindRBrack {
			p.pos++
			break
		}
		valTok, _ := p.next()
		values = append(values, p.resolveValue(valTok))
		if nextTok, ok := p.peek(); ok && nextTok.kind == tokKindComma {
			p.pos++
		}
	}
	return values, nil
}

func (p *condParser) resolveValue(tok condToken) string {
	if tok.kind == tokKindString || tok.kind == tokKindNumber {
		return tok.val
	}
	switch strings.ToLower(tok.val) {
	case "client.country":
		return strings.ToUpper(strings.TrimSpace(p.ctx.Country))
	case "client.region":
		return strings.ToUpper(strings.TrimSpace(p.ctx.Region))
	case "client.asn":
		return strconv.FormatUint(uint64(p.ctx.ASN), decimalBase)
	case "client.ip_family":
		return strings.ToLower(strings.TrimSpace(p.ctx.IPFamily))
	case "domain":
		return strings.ToLower(strings.TrimSpace(p.ctx.Domain))
	case "qtype":
		return strings.ToUpper(strings.TrimSpace(p.ctx.QType))
	default:
		return tok.val
	}
}
