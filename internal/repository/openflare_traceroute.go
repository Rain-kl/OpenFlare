// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

// CreateOpenFlareTracerouteRecord persists a traceroute result record.
func CreateOpenFlareTracerouteRecord(ctx context.Context, record *model.OpenFlareTracerouteRecord) error {
	if record == nil {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	if strings.TrimSpace(record.HopsJSON) == "" {
		record.HopsJSON = "[]"
	}
	if strings.TrimSpace(record.ASPathJSON) == "" {
		record.ASPathJSON = "[]"
	}
	return conn.Create(record).Error
}

// ListOpenFlareTracerouteRecords returns filtered paginated traceroute history records.
func ListOpenFlareTracerouteRecords(ctx context.Context, query model.TracerouteRecordQuery) ([]*model.OpenFlareTracerouteRecord, int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, 0, errors.New(errDatabaseNotInitialized)
	}
	q := conn.Model(&model.OpenFlareTracerouteRecord{})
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
			return []*model.OpenFlareTracerouteRecord{}, 0, nil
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

	var rows []*model.OpenFlareTracerouteRecord
	if err := q.Order("created_at DESC, id DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ListRecentOpenFlareTracerouteRecordsSince returns recent traceroute records since cutoff for matrix rollup.
func ListRecentOpenFlareTracerouteRecordsSince(ctx context.Context, since time.Time, limit int) ([]*model.OpenFlareTracerouteRecord, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	q := conn.Model(&model.OpenFlareTracerouteRecord{})
	if !since.IsZero() {
		q = q.Where("created_at >= ?", since.UTC())
	}
	q = q.Order("created_at DESC, id DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var rows []*model.OpenFlareTracerouteRecord
	if err := q.Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*model.OpenFlareTracerouteRecord{}, nil
		}
		return nil, err
	}
	return rows, nil
}

// DeleteOpenFlareTracerouteRecordsBefore deletes historical traceroute records older than cutoff.
func DeleteOpenFlareTracerouteRecordsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, errors.New(errDatabaseNotInitialized)
	}
	res := conn.Where("created_at < ?", cutoff.UTC()).Delete(&model.OpenFlareTracerouteRecord{})
	return res.RowsAffected, res.Error
}
