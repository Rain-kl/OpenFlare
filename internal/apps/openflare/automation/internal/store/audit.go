// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm/clause"
)

// AuditEntry contains the execution metadata visible to administrators.
type AuditEntry struct {
	RequestID          string    `json:"request_id"`
	UserID             uint64    `json:"user_id,string"`
	Username           string    `json:"username"`
	GrantID            string    `json:"grant_id"`
	Transport          string    `json:"transport"`
	ClientIP           string    `json:"client_ip"`
	OperationID        string    `json:"operation_id"`
	Effect             string    `json:"effect"`
	Method             string    `json:"method"`
	Path               string    `json:"path"`
	TargetSummary      string    `json:"target_summary"`
	KeyHash            string    `json:"idempotency_key_hash"`
	IdempotentReplayed bool      `json:"idempotent_replayed"`
	StatusCode         int       `json:"status_code"`
	ErrorCode          string    `json:"error_code"`
	DurationMS         int64     `json:"duration_ms" gorm:"column:duration_ms"`
	CreatedAt          time.Time `json:"created_at"`
}

type auditRow AuditEntry

func (auditRow) TableName() string { return "w_automation_audit_logs" }

// SaveAudit records an attempt before execution or updates it with the final outcome.
// An upsert lets completion record the outcome even if the initial insert failed.
func SaveAudit(ctx context.Context, entry AuditEntry) error {
	row := auditRow(entry)
	return automationDB(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "request_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"status_code", "error_code", "idempotent_replayed", "duration_ms"}),
	}).Create(&row).Error
}

// AuditQuery filters the history with bounded offset pagination.
type AuditQuery struct {
	Page      int        `form:"page" binding:"omitempty,min=1,max=1000000"`
	PageSize  int        `form:"page_size" binding:"omitempty,min=1,max=100"`
	Transport string     `form:"transport" binding:"omitempty,oneof=cli mcp"`
	Operation string     `form:"operation" binding:"max=128"`
	Status    *int       `form:"status_code" binding:"omitempty,min=0,max=599"`
	Replayed  *bool      `form:"replayed"`
	Search    string     `form:"search" binding:"max=128"`
	From      *time.Time `form:"from"`
	To        *time.Time `form:"to"`
}

// AuditPage contains the matching attempt count and the requested page.
type AuditPage struct {
	Total   int64        `json:"total"`
	Results []AuditEntry `json:"results"`
}

// ListAudit reads recent attempts, newest first.
func ListAudit(ctx context.Context, filter AuditQuery, cutoff time.Time) (AuditPage, error) {
	query := automationDB(ctx).Model(&auditRow{}).Where("created_at >= ?", cutoff)
	if filter.Transport != "" {
		query = query.Where("transport = ?", filter.Transport)
	}
	if filter.Operation != "" {
		query = query.Where("operation_id = ?", filter.Operation)
	}
	if filter.Status != nil {
		query = query.Where("status_code = ?", *filter.Status)
	}
	if filter.Replayed != nil {
		query = query.Where("idempotent_replayed = ?", *filter.Replayed)
	}
	if filter.From != nil {
		query = query.Where("created_at >= ?", *filter.From)
	}
	if filter.To != nil {
		query = query.Where("created_at <= ?", *filter.To)
	}
	if term := strings.TrimSpace(filter.Search); term != "" {
		escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.ToLower(term))
		pattern := "%" + escaped + "%"
		query = query.Where("(LOWER(username) LIKE ? ESCAPE '!' OR LOWER(request_id) LIKE ? ESCAPE '!' OR LOWER(target_summary) LIKE ? ESCAPE '!' OR LOWER(error_code) LIKE ? ESCAPE '!')",
			pattern, pattern, pattern, pattern)
	}
	result := AuditPage{Results: []AuditEntry{}}
	if err := query.Count(&result.Total).Error; err != nil || result.Total == 0 {
		return result, err
	}
	err := query.Order("created_at DESC, request_id DESC").Offset((filter.Page - 1) * filter.PageSize).
		Limit(filter.PageSize).Find(&result.Results).Error
	return result, err
}

// PruneAudit removes attempts recorded before cutoff.
func PruneAudit(ctx context.Context, cutoff time.Time) (int64, error) {
	result := automationDB(ctx).Where("created_at < ?", cutoff).Delete(&auditRow{})
	return result.RowsAffected, result.Error
}
