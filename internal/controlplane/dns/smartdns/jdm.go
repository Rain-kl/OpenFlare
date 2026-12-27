// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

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

	jdmKeyMode        = "mode"
	jdmKeyMaxAnswers  = "max_answers"
	jdmKeyTTL         = "ttl"
	jdmKeyUseTags     = "use_tag_weights"
	jdmKeyWeightLat   = "weights.latency"
	jdmKeyWeightLoad  = "weights.load"
	jdmKeyWeightGeo   = "weights.geo"
	jdmKeyFilterNodes = "filters.node_ids"
	jdmKeyFilterCtry  = "filters.countries"
	jdmKeyFilterTags  = "filters.tags"
	jdmKeyRouting     = "routing"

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
} // @name apps_openflare_smartdns.PolicyWeights

// PolicyFilters constrains candidate edge nodes before scoring.
type PolicyFilters struct {
	NodeIDs   []string        `json:"node_ids"`
	Countries []string        `json:"countries"`
	Tags      []string        `json:"tags"`
	Exclude   *PoolExclusions `json:"exclude,omitempty"`
} // @name apps_openflare_smartdns.PolicyFilters

// PoolExclusions removes any node matching a listed identifier, country, or tag.
type PoolExclusions struct {
	NodeIDs   []string `json:"node_ids"`
	Countries []string `json:"countries"`
	Tags      []string `json:"tags"`
} // @name apps_openflare_smartdns.PoolExclusions

// AnswerPool defines a backup pool and overrides inherited response settings.
type AnswerPool struct {
	Filters    PolicyFilters `json:"filters"`
	MaxAnswers *int          `json:"max_answers,omitempty"`
	TTL        *int          `json:"ttl,omitempty"`
	Overflow   bool          `json:"overflow,omitempty"`
} // @name apps_openflare_smartdns.AnswerPool

// BranchRouting limits a resolved action to its pools or returns no records.
type BranchRouting struct {
	CNAME   *string       `json:"cname,omitempty"`
	Primary PolicyFilters `json:"primary"`
	Backup  *AnswerPool   `json:"backup,omitempty"`
	NoData  bool          `json:"no_data,omitempty"`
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
} // @name apps_openflare_smartdns.PolicyConfig

// FlowGraph represents the ReactFlow visual policy builder state.
type FlowGraph struct {
	Nodes []FlowNode `json:"nodes"`
	Edges []FlowEdge `json:"edges"`
} // @name apps_openflare_smartdns.FlowGraph

// FlowNode is one node in the visual policy builder.
type FlowNode struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"` // input | condition | action | output
	Label    string       `json:"label"`
	Position FlowPosition `json:"position"`
	Data     FlowNodeData `json:"data"`
} // @name apps_openflare_smartdns.FlowNode

// FlowPosition stores UI canvas coordinates.
type FlowPosition struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
} // @name apps_openflare_smartdns.FlowPosition

// FlowNodeData holds typed configuration for condition/action visual nodes.
type FlowNodeData struct {
	TargetCNAME   *string          `json:"target_cname,omitempty"`
	HitPolicy     string           `json:"hit_policy,omitempty"`
	Cases         []FlowSwitchCase `json:"cases,omitempty"`
	Mode          string           `json:"mode,omitempty"`
	Weights       *PolicyWeights   `json:"weights,omitempty"`
	UseTagWeights *bool            `json:"use_tag_weights,omitempty"`
	Filters       *PolicyFilters   `json:"filters,omitempty"`
	MaxAnswers    *int             `json:"max_answers,omitempty"`
	TTL           *int             `json:"ttl,omitempty"`
	StrictPool    bool             `json:"strict_pool,omitempty"`
	Backup        *AnswerPool      `json:"backup,omitempty"`
	NoData        bool             `json:"no_data,omitempty"`
} // @name apps_openflare_smartdns.FlowNodeData

// FlowSwitchCase describes one conditional branch in a visual condition node.
type FlowSwitchCase struct {
	ID        string          `json:"id"`
	Label     string          `json:"label"`
	Condition string          `json:"condition"`
	Match     []FlowPredicate `json:"match,omitempty"`
} // @name apps_openflare_smartdns.FlowSwitchCase

// FlowEdge connects visual builder nodes (and condition case handles).
type FlowEdge struct {
	ID           string `json:"id"`
	Source       string `json:"source"`
	SourceHandle string `json:"source_handle,omitempty"`
	Target       string `json:"target"`
} // @name apps_openflare_smartdns.FlowEdge

// JDMDocument follows the zen-engine 2.x BaseDecisionContent JSON wire format.
type JDMDocument struct {
	Nodes   []JDMNode         `json:"nodes"`
	Edges   []JDMEdge         `json:"edges"`
	Request *JDMRequestFields `json:"smartdns_request,omitempty"`
}

// JDMRequestFields describes additional inputs required by the compiled policy.
type JDMRequestFields struct {
	PreciseClient bool            `json:"precise_client,omitempty"`
	IPv4Scope     int             `json:"ipv4_scope,omitempty"`
	IPv6Scope     int             `json:"ipv6_scope,omitempty"`
	TimeZones     []string        `json:"time_zones,omitempty"`
	Strings       []string        `json:"strings,omitempty"`
	Pools         []BranchRouting `json:"pools,omitempty"`
	locations     []*time.Location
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
	PassThrough bool                `json:"passThrough,omitempty"`
}

// JDMExpressionItem represents a single key assignment in an expressionNode.
type JDMExpressionItem struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

// DefaultPolicyConfig returns the defaults for the selected policy strategy.
func DefaultPolicyConfig(strategy string) PolicyConfig {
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
		return "", newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	doc := JDMDocument{
		Nodes: make([]JDMNode, 0, len(graph.Nodes)),
		Edges: make([]JDMEdge, 0, len(graph.Edges)),
	}
	request := &JDMRequestFields{}
	for _, n := range graph.Nodes {
		jNode, err := compileFlowNode(n, request)
		if err != nil {
			return "", err
		}
		doc.Nodes = append(doc.Nodes, jNode)
	}
	if request.PreciseClient || len(request.TimeZones)+len(request.Strings)+len(request.Pools) > 0 {
		doc.Request = request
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

func compileFlowNode(n FlowNode, request *JDMRequestFields) (JDMNode, error) {
	id := strings.TrimSpace(n.ID)
	if id == "" || !validJDMIdentifier.MatchString(id) {
		return JDMNode{}, newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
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
		sw, err := compileSwitchFlowContent(n.Data, request)
		if err != nil {
			return JDMNode{}, err
		}
		jNode.Type = jdmNodeSwitch
		jNode.Content = sw
	case "action", "expression", "expressionnode":
		data := n.Data
		if err := data.normalizeAction(n.ID); err != nil {
			return JDMNode{}, err
		}
		jNode.Type = jdmNodeExpression
		routing := data.TargetCNAME != nil || data.NoData || data.StrictPool || data.Backup != nil || (data.Filters != nil && data.Filters.Exclude != nil)
		primary := data.Filters
		if routing {
			data.Filters = nil
		}
		expressions := buildExpressionsFromAction(data)
		if routing {
			pool := BranchRouting{CNAME: data.TargetCNAME, Backup: data.Backup, NoData: data.NoData}
			if primary != nil {
				pool.Primary = *primary
			}
			expressions = append(expressions, JDMExpressionItem{
				ID: jdmKeyRouting, Key: jdmKeyRouting, Value: fmt.Sprintf("pools.r%d", len(request.Pools)),
			})
			request.Pools = append(request.Pools, pool)
		}
		jNode.Content = JDMExpressionContent{Expressions: expressions, PassThrough: true}
	default:
		return JDMNode{}, newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	return jNode, nil
}

func (data *FlowNodeData) normalizeAction(id string) error {
	if data.TargetCNAME != nil {
		target, err := canonicalAlias(*data.TargetCNAME)
		if err != nil || data.NoData || data.StrictPool || data.Filters != nil || data.Backup != nil || data.MaxAnswers != nil || data.Weights != nil || data.UseTagWeights != nil || data.Mode != "" {
			return newDomainError(http.StatusBadRequest, id+": CNAME requires a complete hostname and optional TTL only")
		}
		data.TargetCNAME = &target
	}
	if data.NoData {
		data.MaxAnswers, data.TTL, data.Backup = nil, nil, nil
	}
	return validateAnswerSettings(data.MaxAnswers, data.TTL)
}

func validateAnswerSettings(maxAnswers, ttl *int) error {
	if maxAnswers != nil && (*maxAnswers < minPolicyMaxAnswers || *maxAnswers > maxPolicyMaxAnswers) {
		return newDomainError(http.StatusBadRequest, errPolicyMaxAnswersInvalid)
	}
	if ttl != nil && (*ttl < MinTTL || *ttl > MaxTTL) {
		return newDomainError(http.StatusBadRequest, errPolicyTTLInvalid)
	}
	return nil
}

func compileSwitchFlowContent(data FlowNodeData, request *JDMRequestFields) (JDMSwitchContent, error) {
	hitPolicy := strings.ToLower(strings.TrimSpace(data.HitPolicy))
	if hitPolicy == "" {
		hitPolicy = jdmHitPolicyFirst
	}
	if hitPolicy != jdmHitPolicyFirst && hitPolicy != jdmHitPolicyCollect {
		return JDMSwitchContent{}, newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	if len(data.Cases) == 0 {
		return JDMSwitchContent{}, newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
	}
	stmts := make([]JDMStatement, 0, len(data.Cases))
	for idx, c := range data.Cases {
		cid := strings.TrimSpace(c.ID)
		if cid == "" || !validJDMIdentifier.MatchString(cid) {
			return JDMSwitchContent{}, newDomainError(http.StatusBadRequest, PolicyGraphInvalidMessage)
		}
		condition, err := compileCaseCondition(c, request)
		if err != nil {
			return JDMSwitchContent{}, newDomainError(http.StatusBadRequest, fmt.Sprintf("SmartDNS branch %d: %s", idx+1, err))
		}
		stmts = append(stmts, JDMStatement{ID: cid, Condition: condition})
	}
	return JDMSwitchContent{HitPolicy: hitPolicy, Statements: stmts}, nil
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
