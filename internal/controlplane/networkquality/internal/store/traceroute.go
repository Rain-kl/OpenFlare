// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

// CreateOpenFlareTracerouteRecord persists a traceroute result record.
func CreateOpenFlareTracerouteRecord(ctx context.Context, record *OpenFlareTracerouteRecord) error {
	if record == nil {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	if strings.TrimSpace(record.HopsJSON) == "" {
		record.HopsJSON = "[]"
	}
	if strings.TrimSpace(record.ASPathJSON) == "" {
		record.ASPathJSON = "[]"
	}
	return conn.Create((*openFlareTracerouteRecordRow)(record)).Error
}

// ListOpenFlareTracerouteRecords returns filtered paginated traceroute history records.
func ListOpenFlareTracerouteRecords(ctx context.Context, query TracerouteRecordQuery) ([]*OpenFlareTracerouteRecord, int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, 0, db.ErrDatabaseNotInitialized
	}
	q := conn.Model(&openFlareTracerouteRecordRow{})
	if nodeID := strings.TrimSpace(query.NodeID); nodeID != "" {
		q = q.Where("node_id = ?", nodeID)
	}
	if target := strings.TrimSpace(query.Target); target != "" {
		q = q.Where(`target LIKE ? ESCAPE '\'`, "%"+util.EscapeLike(target)+"%")
	}
	if triggerType := strings.TrimSpace(query.TriggerType); triggerType != "" {
		q = q.Where("trigger_type = ?", triggerType)
	}
	if query.TargetASN > 0 {
		q = q.Where("target_asn = ?", query.TargetASN)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*OpenFlareTracerouteRecord{}, 0, nil
		}
		return nil, 0, err
	}

	page := max(query.Page, 1)
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = networkIntelDefaultPageSize
	} else if pageSize > tracerouteMaxPageSize {
		pageSize = tracerouteMaxPageSize
	}

	var rows []*openFlareTracerouteRecordRow
	if err := q.Order("created_at DESC, id DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return convertRows(rows, func(r *openFlareTracerouteRecordRow) *OpenFlareTracerouteRecord {
		return (*OpenFlareTracerouteRecord)(r)
	}), total, nil
}

// ListRecentOpenFlareTracerouteRecordsSince returns recent traceroute records since cutoff for matrix rollup.
func ListRecentOpenFlareTracerouteRecordsSince(ctx context.Context, since time.Time, limit int) ([]*OpenFlareTracerouteRecord, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	q := conn.Model(&openFlareTracerouteRecordRow{})
	if !since.IsZero() {
		q = q.Where("created_at >= ?", since.UTC())
	}
	q = q.Order("created_at DESC, id DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var rows []*openFlareTracerouteRecordRow
	if err := q.Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*OpenFlareTracerouteRecord{}, nil
		}
		return nil, err
	}
	return convertRows(rows, func(r *openFlareTracerouteRecordRow) *OpenFlareTracerouteRecord {
		return (*OpenFlareTracerouteRecord)(r)
	}), nil
}
