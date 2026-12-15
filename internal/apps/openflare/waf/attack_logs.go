// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const attackEventWindowSeconds = 300

type attackLogQuery struct {
	Page       int    `form:"page" binding:"min=0,max=1000000"` // Zero-based page
	PageSize   int    `form:"page_size" binding:"min=0,max=100"`
	RemoteAddr string `form:"remote_addr" binding:"max=128"`
	Host       string `form:"host" binding:"max=255"`
	NodeID     string `form:"node_id" binding:"max=64"`
	Action     string `form:"action" binding:"omitempty,oneof=all blocked observed"`
	Since      int64  `form:"since" binding:"min=0"` // Unix seconds, inclusive
	Until      int64  `form:"until" binding:"min=0"` // Unix seconds, exclusive
	Exact      bool   `form:"exact"`                 // Exact host and source IP
}

type attackLogEntry struct {
	ID           uint64    `json:"id,string"`
	NodeID       string    `json:"node_id"`
	LoggedAt     time.Time `json:"logged_at"`
	RemoteAddr   string    `json:"remote_addr"`
	Region       string    `json:"region"`
	Host         string    `json:"host"`
	Path         string    `json:"path"`
	StatusCode   int       `json:"status_code"`
	FlowNodeName string    `json:"flow_node_name,omitempty"`
	FlowNodeType string    `json:"flow_node_type,omitempty"`
	protocol.WAFAuditSummary
}

type attackLogPage[T any] struct {
	Total   int64 `json:"total"`
	Results []T   `json:"results"`
}

type attackLogRequestQuery struct {
	NodeID   string `form:"node_id" binding:"required,max=64"`
	LoggedAt int64  `form:"logged_at" binding:"required,min=1,max=253402300798"` // Unix seconds
}

type attackLogRequestResult struct {
	Request *protocol.WAFRequestPreview `json:"request"`
}

// AttackLogQuery defines query filters for WAF attack logs and aggregated attack events.
type AttackLogQuery = attackLogQuery

// AttackLogEntry summarizes one WAF inspection record.
type AttackLogEntry = attackLogEntry

// AttackLogPage wraps paginated WAF log or event results.
type AttackLogPage[T any] = attackLogPage[T]

// AttackLogRequestQuery locates the audited HTTP request preview for one attack log record.
type AttackLogRequestQuery = attackLogRequestQuery

// AttackLogRequestResult wraps the reconstructed HTTP request preview.
type AttackLogRequestResult = attackLogRequestResult

// Filter converts query inputs into a validated logstore filter.
func (input attackLogQuery) Filter(defaultAction string, now time.Time) (model.OpenFlareAccessLogQuery, error) {
	return input.filter(defaultAction, now)
}

// ListAttackLogs returns paginated WAF inspection logs matching the query.
func ListAttackLogs(ctx context.Context, query model.OpenFlareAccessLogQuery) (AttackLogPage[AttackLogEntry], error) {
	return listAttackLogs(ctx, query)
}

// GetAttackLogRequest returns the reconstructed HTTP request preview for a single attack log record.
func GetAttackLogRequest(ctx context.Context, id uint64, input AttackLogRequestQuery) (*AttackLogRequestResult, error) {
	return getAttackLogRequest(ctx, id, input)
}

// ListAttackEvents returns paginated aggregated WAF attack events.
func ListAttackEvents(ctx context.Context, query model.OpenFlareAccessLogQuery) (AttackLogPage[model.OpenFlareAttackEvent], error) {
	return listAttackEvents(ctx, query)
}

func (input attackLogQuery) filter(defaultAction string, now time.Time) (model.OpenFlareAccessLogQuery, error) {
	query := model.OpenFlareAccessLogQuery{
		RemoteAddr: strings.TrimSpace(input.RemoteAddr), Host: strings.ToLower(strings.TrimSpace(input.Host)),
		NodeID: input.NodeID, Page: input.Page, PageSize: input.PageSize, WAFAction: input.Action,
		ExactRemoteAddr: input.Exact, Until: now, Since: now.Add(-24 * time.Hour),
	}
	if input.Since != 0 {
		query.Since = time.Unix(input.Since, 0).UTC()
	}
	if input.Until != 0 {
		query.Until = time.Unix(input.Until, 0).UTC()
		if input.Since == 0 {
			query.Since = query.Until.Add(-24 * time.Hour)
		}
	}
	if !query.Since.Before(query.Until) {
		return query, errors.New(errAttackLogFilters)
	}
	if input.Exact && query.Host != "" {
		query.Hosts = []string{query.Host}
	}
	if query.WAFAction == "" {
		query.WAFAction = defaultAction
	}
	if query.PageSize == 0 {
		query.PageSize = 25
	}
	return query, nil
}

func listAttackLogs(ctx context.Context, query model.OpenFlareAccessLogQuery) (attackLogPage[attackLogEntry], error) {
	store, err := logstore.Active(ctx)
	if err != nil {
		return attackLogPage[attackLogEntry]{}, err
	}
	total, _, _, err := store.AccessLogs.Count(ctx, query)
	if err != nil {
		return attackLogPage[attackLogEntry]{}, err
	}
	rows, err := store.AccessLogs.List(ctx, query)
	if err != nil {
		return attackLogPage[attackLogEntry]{}, err
	}
	result := attackLogPage[attackLogEntry]{Total: total, Results: make([]attackLogEntry, 0, len(rows))}
	var flowIDs []uint
	for _, row := range rows {
		var audit protocol.WAFAuditSummary
		if err := json.Unmarshal([]byte(row.WAFAudit), &audit); err != nil {
			return attackLogPage[attackLogEntry]{}, err
		}
		if audit.FlowID > 0 {
			flowIDs = append(flowIDs, audit.FlowID)
		}
		result.Results = append(result.Results, attackLogEntry{
			ID: row.ID, NodeID: row.NodeID, LoggedAt: row.LoggedAt, RemoteAddr: row.RemoteAddr,
			Region: row.Region, Host: row.Host, Path: row.Path, StatusCode: row.StatusCode, WAFAuditSummary: audit,
		})
	}
	enrichAttackLogFlowMeta(ctx, result.Results, flowIDs)
	return result, nil
}

func enrichAttackLogFlowMeta(ctx context.Context, entries []attackLogEntry, flowIDs []uint) {
	if len(flowIDs) == 0 {
		return
	}
	flowMetas, err := cpsecurity.ResolveWAFFlowMeta(ctx, flowIDs)
	if err != nil {
		logger.WarnF(ctx, "[OpenFlareWAF] resolve WAF flow metadata: %v", err)
		return
	}
	for i := range entries {
		entry := &entries[i]
		flow, ok := flowMetas[entry.FlowID]
		if !ok {
			continue
		}
		if entry.FlowName == "" {
			entry.FlowName = flow.Name
		}
		if node, ok := flow.Nodes[entry.FlowNodeID]; ok {
			entry.FlowNodeName = node.Label
			entry.FlowNodeType = node.Type
		}
	}
}

func getAttackLogRequest(ctx context.Context, id uint64, input attackLogRequestQuery) (*attackLogRequestResult, error) {
	store, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	since := time.Unix(input.LoggedAt, 0).UTC()
	rows, err := store.AccessLogs.List(ctx, model.OpenFlareAccessLogQuery{
		ID: id, WAFAction: "all", NodeID: input.NodeID, Since: since, Until: since.Add(time.Second), PageSize: 1,
	})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var result attackLogRequestResult
	if err := json.Unmarshal([]byte(rows[0].WAFAudit), &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func listAttackEvents(ctx context.Context, query model.OpenFlareAccessLogQuery) (attackLogPage[model.OpenFlareAttackEvent], error) {
	store, err := logstore.Active(ctx)
	if err != nil {
		return attackLogPage[model.OpenFlareAttackEvent]{}, err
	}
	rows, total, err := store.AccessLogs.AttackEvents(ctx, query, attackEventWindowSeconds)
	return attackLogPage[model.OpenFlareAttackEvent]{Total: total, Results: rows}, err
}
