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
	"gorm.io/gorm"
)

// ObservedASEdge describes a newly observed AS-to-AS hop measurement to merge into of_as_topology_edges.
type ObservedASEdge struct {
	SrcASN   uint32
	DstASN   uint32
	EdgeType string
	HopRTTMs float64
	SeenAt   time.Time
}

// UpsertOpenFlareASTopologyEdges merges observed AS-to-AS edges into of_as_topology_edges.
func UpsertOpenFlareASTopologyEdges(ctx context.Context, edges []ObservedASEdge) error {
	if len(edges) == 0 {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		for _, edge := range edges {
			if edge.SrcASN == 0 || edge.DstASN == 0 || edge.SrcASN == edge.DstASN {
				continue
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

			var existing model.OpenFlareASTopologyEdge
			err := tx.Where("src_asn = ? AND dst_asn = ?", edge.SrcASN, edge.DstASN).First(&existing).Error
			if err != nil {
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				row := model.OpenFlareASTopologyEdge{
					SrcASN:      edge.SrcASN,
					DstASN:      edge.DstASN,
					EdgeType:    edgeType,
					AvgHopRTTMs: rtt,
					MinHopRTTMs: rtt,
					SampleCount: 1,
					LastSeenAt:  &seenAt,
				}
				if createErr := tx.Create(&row).Error; createErr != nil {
					return createErr
				}
				continue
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
				return err
			}
		}
		return nil
	})
}

// ListOpenFlareASTopologyEdges lists observed AS topology edges ordered by sample count desc.
func ListOpenFlareASTopologyEdges(ctx context.Context, limit int) ([]*model.OpenFlareASTopologyEdge, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	q := conn.Model(&model.OpenFlareASTopologyEdge{}).Order("sample_count DESC, id DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var rows []*model.OpenFlareASTopologyEdge
	if err := q.Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*model.OpenFlareASTopologyEdge{}, nil
		}
		return nil, err
	}
	return rows, nil
}

// ListOpenFlareASTopologyEdgesByASN returns observed AS topology edges connected to the given ASN.
func ListOpenFlareASTopologyEdgesByASN(ctx context.Context, asn uint32) ([]*model.OpenFlareASTopologyEdge, error) {
	if asn == 0 {
		return []*model.OpenFlareASTopologyEdge{}, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var rows []*model.OpenFlareASTopologyEdge
	if err := conn.Where("src_asn = ? OR dst_asn = ?", asn, asn).
		Order("sample_count DESC, id DESC").
		Limit(asTopologyMaxEdgeLimit).
		Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*model.OpenFlareASTopologyEdge{}, nil
		}
		return nil, err
	}
	return rows, nil
}
