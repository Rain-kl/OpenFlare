// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

// WAFAudit describes the graph decision, matching rules, and optional request preview.
type WAFAudit struct {
	WAFAuditSummary
	Request *WAFRequestPreview `json:"request,omitempty"`
}

// WAFFamilyContribution records a non-zero SCEF correlation family contribution in an audit.
type WAFFamilyContribution struct {
	FamilyID string `json:"family_id"`
	Units    uint64 `json:"units"`
}

// WAFAuditSummary is the decision metadata shown in the attack log list.
type WAFAuditSummary struct {
	Action                    string                  `json:"action"`
	Reason                    string                  `json:"reason"`
	Method                    string                  `json:"method"`
	HTTPS                     bool                    `json:"https"`
	FlowID                    uint                    `json:"flow_id"`
	FlowName                  string                  `json:"flow_name"`
	FlowNodeID                string                  `json:"flow_node_id"`
	AttackGroupID             uint                    `json:"attack_group_id,omitempty"`
	AttackGroupName           string                  `json:"attack_group_name,omitempty"`
	AnomalyScore              uint32                  `json:"anomaly_score,omitempty"`
	Rules                     []WAFRuleMatch          `json:"rules,omitempty"`
	SnapshotID                string                  `json:"snapshot_id,omitempty"`
	PolicyID                  string                  `json:"policy_id,omitempty"`
	ScaleID                   string                  `json:"scale_id,omitempty"`
	InspectionStatus          string                  `json:"inspection_status,omitempty"`
	CalibrationStatus         string                  `json:"calibration_status,omitempty"`
	RawUnits                  uint64                  `json:"raw_units,omitempty"`
	RawBlockBoundary          uint64                  `json:"raw_block_boundary,omitempty"`
	ProtectionContractVersion string                  `json:"protection_contract_version,omitempty"`
	ProtectedPatternsMatched  []string                `json:"protected_patterns_matched,omitempty"`
	InspectionCapability      string                  `json:"inspection_capability,omitempty"`
	InspectionFailureReason   string                  `json:"inspection_failure_reason,omitempty"`
	DecisionBranch            string                  `json:"decision_branch,omitempty"`
	DisplayScore              *float64                `json:"display_score,omitempty"`
	MaxEvidenceWeight         uint64                  `json:"max_evidence_weight,omitempty"`
	GroupCount                uint32                  `json:"group_count,omitempty"`
	FamilyContributions       []WAFFamilyContribution `json:"family_contributions,omitempty"`
	CandidateDecision         string                  `json:"candidate_decision,omitempty"`
	ActualAction              string                  `json:"actual_action,omitempty"`
	DecisionReason            string                  `json:"decision_reason,omitempty"`
	ScoreComplete             *bool                   `json:"score_complete,omitempty"`
}

// WAFRequestPreview contains a bounded reconstruction of the request as parsed by the edge.
type WAFRequestPreview struct {
	Message     string `json:"message"`
	Truncated   bool   `json:"truncated"`
	BodyOmitted bool   `json:"body_omitted"`
}

// DetectionBatch contains bounded evidence for one request; the primary WAF audit carries its action.
type DetectionBatch struct {
	Events    []DetectionEvent `json:"events"`
	Truncated bool             `json:"truncated"`
}

// DetectionEvent identifies one rule observation or a policy decision without a rule.
type DetectionEvent struct {
	EventID       string  `json:"event_id"`
	FlowID        uint64  `json:"flow_id"`
	FlowNodeID    string  `json:"flow_node_id"`
	Reason        string  `json:"reason"`
	AttackGroupID *uint64 `json:"attack_group_id,omitempty"`
	RuleID        *uint32 `json:"rule_id,omitempty"`
	RuleLevel     string  `json:"rule_level,omitempty"`
	// Positive evidence for a complete primary preset block, never a client assertion.
	EffectiveAttackRule *bool `json:"effective_attack_rule,omitempty"`
}

// WAFRuleMatch is the identifying metadata for a matching attack protection rule.
type WAFRuleMatch struct {
	ID       uint   `json:"id"`
	Category string `json:"category"`
	Message  string `json:"message"`
	Level    string `json:"level"`
}
