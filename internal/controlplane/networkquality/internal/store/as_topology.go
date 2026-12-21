// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store persists network quality and probe state in the relational database.
package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/types"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
)

// UpsertOpenFlareASTopologyEdges merges observed AS-to-AS edges into of_as_topology_edges.
func UpsertOpenFlareASTopologyEdges(ctx context.Context, edges []types.ObservedASEdge) error {
	if len(edges) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	mutated := false
	err := conn.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		for _, edge := range edges {
			changed, edgeErr := upsertASTopologyEdge(tx, edge, now)
			if edgeErr != nil {
				return edgeErr
			}
			if changed {
				mutated = true
			}
		}
		return nil
	})
	if err == nil && mutated {
		BumpTopologyVersion(ctx)
	}
	return err
}

func upsertASTopologyEdge(tx *gorm.DB, edge types.ObservedASEdge, now time.Time) (bool, error) {
	if edge.SrcASN == 0 || edge.DstASN == 0 || edge.SrcASN == edge.DstASN {
		return false, nil
	}
	edgeType := strings.TrimSpace(edge.EdgeType)
	if edgeType == "" {
		edgeType = "observed"
	}
	seenAt := edge.SeenAt.UTC()
	if seenAt.IsZero() {
		seenAt = now
	}
	rtt := max(edge.HopRTTMs, 0)

	var existing openFlareASTopologyEdgeRow
	err := tx.Where("src_asn = ? AND dst_asn = ?", edge.SrcASN, edge.DstASN).First(&existing).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
		row := openFlareASTopologyEdgeRow{
			SrcASN:      edge.SrcASN,
			DstASN:      edge.DstASN,
			EdgeType:    edgeType,
			AvgHopRTTMs: rtt,
			MinHopRTTMs: rtt,
			SampleCount: 1,
			LastSeenAt:  &seenAt,
		}
		if createErr := tx.Create(&row).Error; createErr != nil {
			return false, createErr
		}
		return true, nil
	}

	totalSamples := existing.SampleCount + 1
	avgRTT := existing.AvgHopRTTMs
	if rtt > 0 {
		if existing.SampleCount <= 0 || existing.AvgHopRTTMs <= 0 {
			avgRTT = rtt
		} else {
			avgRTT = (existing.AvgHopRTTMs*float64(existing.SampleCount) + rtt) / float64(totalSamples)
		}
	}
	minRTT := existing.MinHopRTTMs
	if rtt > 0 && (minRTT <= 0 || rtt < minRTT) {
		minRTT = rtt
	}
	if err := tx.Model(&existing).Updates(map[string]any{
		"edge_type":      edgeType,
		"avg_hop_rtt_ms": avgRTT,
		"min_hop_rtt_ms": minRTT,
		"sample_count":   totalSamples,
		colLastSeenAt:    seenAt,
	}).Error; err != nil {
		return false, err
	}
	return true, nil
}

// ListOpenFlareASTopologyEdges lists observed AS topology edges ordered by sample count desc.
func ListOpenFlareASTopologyEdges(ctx context.Context, limit int) ([]*OpenFlareASTopologyEdge, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	q := conn.Model(&openFlareASTopologyEdgeRow{}).Order("sample_count DESC, id DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var rows []*openFlareASTopologyEdgeRow
	if err := q.Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*OpenFlareASTopologyEdge{}, nil
		}
		return nil, err
	}
	return convertRows(rows, func(r *openFlareASTopologyEdgeRow) *OpenFlareASTopologyEdge {
		return (*OpenFlareASTopologyEdge)(r)
	}), nil
}

// ListOpenFlareASTopologyEdgesByASN returns observed AS topology edges connected to the given ASN.
func ListOpenFlareASTopologyEdgesByASN(ctx context.Context, asn uint32) ([]*OpenFlareASTopologyEdge, error) {
	if asn == 0 {
		return []*OpenFlareASTopologyEdge{}, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []*openFlareASTopologyEdgeRow
	if err := conn.Where("src_asn = ? OR dst_asn = ?", asn, asn).
		Order("sample_count DESC, id DESC").
		Limit(asTopologyMaxEdgeLimit).
		Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*OpenFlareASTopologyEdge{}, nil
		}
		return nil, err
	}
	return convertRows(rows, func(r *openFlareASTopologyEdgeRow) *OpenFlareASTopologyEdge {
		return (*OpenFlareASTopologyEdge)(r)
	}), nil
}
