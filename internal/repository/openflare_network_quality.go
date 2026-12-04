// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// InsertOpenFlareNetworkQualitySample enqueues an aggregated network quality sample into logstore.
func InsertOpenFlareNetworkQualitySample(ctx context.Context, record *model.OpenFlareNetworkQualitySample) error {
	s, err := logstore.Active(ctx)
	if err != nil {
		return err
	}
	return s.Observability.InsertNetworkQualitySample(ctx, record)
}

// ListOpenFlareNetworkQualitySamplesSince reads recent network quality samples from the active logstore backend.
func ListOpenFlareNetworkQualitySamplesSince(ctx context.Context, since time.Time, limit int) ([]analyticsmodel.NetworkQualitySample, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.Observability.ListNetworkQualitySamplesSince(ctx, since, limit)
}

// ListOpenFlareNetworkQualitySamplesPage reads keyset-paginated recent network quality samples from the active logstore backend.
func ListOpenFlareNetworkQualitySamplesPage(ctx context.Context, since time.Time, beforeTime *time.Time, beforeID uint64, limit int) ([]analyticsmodel.NetworkQualitySample, error) {
	s, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return s.Observability.ListNetworkQualitySamplesPage(ctx, since, beforeTime, beforeID, limit)
}

// UpsertOpenFlareNetworkQualityMatrixBatch atomically upserts 6-tuple quality matrix rows.
func UpsertOpenFlareNetworkQualityMatrixBatch(ctx context.Context, rows []*model.OpenFlareNetworkQualityMatrix) error {
	conn := db.DB(ctx)
	if conn == nil {
		return errors.New(errDatabaseNotInitialized)
	}
	return upsertNetworkQualityMatrixTx(conn, rows)
}

// ReplaceOpenFlareNetworkQualityMatrixSnapshot atomically updates measured matrix rows and clears
// legacy mixed rows (stats_version < 2), persisted predicted rows, and expired rows in a single transaction.
func ReplaceOpenFlareNetworkQualityMatrixSnapshot(ctx context.Context, rows []*model.OpenFlareNetworkQualityMatrix, staleCutoff time.Time) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, errors.New(errDatabaseNotInitialized)
	}
	var pruned int64
	err := conn.Transaction(func(tx *gorm.DB) error {
		if err := upsertNetworkQualityMatrixTx(tx, rows); err != nil {
			return err
		}
		res := tx.Where(
			"data_source = ? OR stats_version < ? OR updated_at < ?",
			model.QualityMatrixDataSourcePredicted,
			model.NetworkQualityStatsVersionHist64,
			staleCutoff.UTC(),
		).Delete(&model.OpenFlareNetworkQualityMatrix{})
		if res.Error != nil {
			return res.Error
		}
		pruned = res.RowsAffected
		return nil
	})
	return pruned, err
}

func upsertNetworkQualityMatrixTx(conn *gorm.DB, rows []*model.OpenFlareNetworkQualityMatrix) error {
	if len(rows) == 0 {
		return nil
	}
	filtered := make([]*model.OpenFlareNetworkQualityMatrix, 0, len(rows))
	for _, row := range rows {
		if row == nil || strings.TrimSpace(row.NodeID) == "" || row.ClientASN == 0 {
			continue
		}
		row.NodeID = strings.TrimSpace(row.NodeID)
		row.ClientCountry = strings.ToUpper(strings.TrimSpace(row.ClientCountry))
		row.ClientRegion = strings.ToUpper(strings.TrimSpace(row.ClientRegion))
		if row.IPFamily = strings.ToLower(strings.TrimSpace(row.IPFamily)); row.IPFamily == "" {
			row.IPFamily = "unknown"
		}
		if row.AggregationLevel = strings.ToLower(strings.TrimSpace(row.AggregationLevel)); row.AggregationLevel == "" {
			row.AggregationLevel = model.QualityAggregationLevelCountry
		}
		if row.StatsVersion <= 0 {
			row.StatsVersion = model.NetworkQualityStatsVersionHist64
		}
		row.ClientASNName = strings.TrimSpace(row.ClientASNName)
		if strings.TrimSpace(row.TraceASPath) == "" {
			row.TraceASPath = "[]"
		}
		if strings.TrimSpace(row.DataSource) == "" {
			row.DataSource = model.QualityMatrixDataSourceMeasured
		}
		if strings.TrimSpace(row.QualityState) == "" {
			row.QualityState = model.QualityStateHealthy
		}
		filtered = append(filtered, row)
	}
	if len(filtered) == 0 {
		return nil
	}
	return conn.Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: colNodeID},
			{Name: colClientASN},
			{Name: colClientCountry},
			{Name: colClientRegion},
			{Name: colIPFamily},
			{Name: colAggregationLevel},
		},
		DoUpdates: clause.AssignmentColumns([]string{
			"node_asn",
			"stats_version",
			"client_asn_name",
			colTCPRTTP50Ms,
			"tcp_rtt_p95_ms",
			"tcp_min_rtt_ms",
			"tcp_retrans_rate",
			colTCPSampleCount,
			"tcp_last_seen_at",
			colProbeRTTP50Ms,
			"probe_loss_rate",
			colProbeSampleCount,
			"probe_proto",
			"probe_last_seen_at",
			colTraceRTTP50Ms,
			"trace_loss_rate",
			"trace_hop_count",
			"trace_as_path",
			"trace_sample_count",
			"trace_last_seen_at",
			colEffectiveRTTMs,
			"observed_rtt_ms",
			"predicted_rtt_ms",
			"short_rtt_p50_ms",
			"short_rtt_p95_ms",
			"short_sample_count",
			colRTTEWMAms,
			colDistinctPrefixCount,
			"geo_base_rtt_ms",
			"geo_accuracy_km",
			"geo_source",
			"geo_confidence",
			"measurement_source",
			"quality_score",
			colConfidence,
			"quality_state",
			"consecutive_good_windows",
			"explore_priority",
			"data_source",
			colLastObservedAt,
			colUpdatedAt,
		}),
	}).CreateInBatches(filtered, networkQualityBatchSize).Error
}

// ListOpenFlareNetworkQualityMatrix returns filtered, paginated network quality matrix entries.
func ListOpenFlareNetworkQualityMatrix(ctx context.Context, query model.NetworkQualityMatrixQuery) ([]*model.OpenFlareNetworkQualityMatrix, int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, 0, errors.New(errDatabaseNotInitialized)
	}
	q := conn.Model(&model.OpenFlareNetworkQualityMatrix{})
	if nodeID := strings.TrimSpace(query.NodeID); nodeID != "" {
		q = q.Where("node_id = ?", nodeID)
	}
	if query.ClientASN > 0 {
		q = q.Where("client_asn = ?", query.ClientASN)
	}
	if country := strings.ToUpper(strings.TrimSpace(query.ClientCountry)); country != "" {
		q = q.Where("client_country = ?", country)
	}
	if region := strings.ToUpper(strings.TrimSpace(query.ClientRegion)); region != "" {
		q = q.Where("client_region = ?", region)
	}
	if family := strings.ToLower(strings.TrimSpace(query.IPFamily)); family != "" {
		q = q.Where("ip_family = ?", family)
	}
	if level := strings.ToLower(strings.TrimSpace(query.AggregationLevel)); level != "" {
		q = q.Where("aggregation_level = ?", level)
	}
	if msrc := strings.ToLower(strings.TrimSpace(query.MeasurementSource)); msrc != "" {
		q = q.Where("measurement_source = ?", msrc)
	}
	if src := strings.ToLower(strings.TrimSpace(query.DataSource)); src != "" {
		q = q.Where("data_source = ?", src)
	}
	if search := strings.TrimSpace(query.Search); search != "" {
		escaped := "%" + util.EscapeLike(search) + "%"
		if parsedASN, err := strconv.ParseUint(strings.TrimPrefix(strings.ToUpper(search), "AS"), 10, 32); err == nil && parsedASN > 0 {
			q = q.Where(
				`client_asn = ? OR node_id LIKE ? ESCAPE '\' OR client_asn_name LIKE ? ESCAPE '\' OR client_country LIKE ? ESCAPE '\' OR client_region LIKE ? ESCAPE '\'`,
				uint32(parsedASN), escaped, escaped, escaped, escaped,
			)
		} else {
			q = q.Where(
				`node_id LIKE ? ESCAPE '\' OR client_asn_name LIKE ? ESCAPE '\' OR client_country LIKE ? ESCAPE '\' OR client_region LIKE ? ESCAPE '\'`,
				escaped, escaped, escaped, escaped,
			)
		}
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*model.OpenFlareNetworkQualityMatrix{}, 0, nil
		}
		return nil, 0, err
	}

	page := max(query.Page, 1)
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = networkIntelDefaultPageSize
	} else if pageSize > networkQualityMaxPageSize {
		pageSize = networkQualityMaxPageSize
	}

	orderCol := networkQualitySortColumn(query.SortBy)
	dir := "DESC"
	if strings.EqualFold(strings.TrimSpace(query.SortOrder), "asc") {
		dir = "ASC"
	}

	var rows []*model.OpenFlareNetworkQualityMatrix
	if err := q.Order(orderCol + " " + dir + ", id DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func networkQualitySortColumn(sortBy string) string {
	switch strings.TrimSpace(strings.ToLower(sortBy)) {
	case colEffectiveRTTMs:
		return colEffectiveRTTMs
	case colTCPRTTP50Ms:
		return colTCPRTTP50Ms
	case colProbeRTTP50Ms:
		return colProbeRTTP50Ms
	case colTraceRTTP50Ms:
		return colTraceRTTP50Ms
	case colTCPSampleCount:
		return colTCPSampleCount
	case colProbeSampleCount:
		return colProbeSampleCount
	case colRTTEWMAms:
		return colRTTEWMAms
	case colDistinctPrefixCount:
		return colDistinctPrefixCount
	case colConfidence:
		return colConfidence
	case colLastObservedAt:
		return colLastObservedAt
	case colUpdatedAt:
		return colUpdatedAt
	case colClientASN:
		return colClientASN
	default:
		return "quality_score"
	}
}

// ListOpenFlareNetworkQualityMatrixMeasured returns measured quality matrix rows for prediction & analysis.
func ListOpenFlareNetworkQualityMatrixMeasured(ctx context.Context) ([]*model.OpenFlareNetworkQualityMatrix, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var rows []*model.OpenFlareNetworkQualityMatrix
	if err := conn.Where("data_source = ?", model.QualityMatrixDataSourceMeasured).
		Order("quality_score DESC, effective_rtt_ms ASC").
		Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*model.OpenFlareNetworkQualityMatrix{}, nil
		}
		return nil, err
	}
	return rows, nil
}

// ListOpenFlareNetworkQualityMatrixByClientASN returns all measured/predicted node quality rows for a client ASN ordered by score.
func ListOpenFlareNetworkQualityMatrixByClientASN(ctx context.Context, clientASN uint32) ([]*model.OpenFlareNetworkQualityMatrix, error) {
	if clientASN == 0 {
		return []*model.OpenFlareNetworkQualityMatrix{}, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var rows []*model.OpenFlareNetworkQualityMatrix
	if err := conn.Where("client_asn = ?", clientASN).Order("quality_score DESC, effective_rtt_ms ASC").Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*model.OpenFlareNetworkQualityMatrix{}, nil
		}
		return nil, err
	}
	return rows, nil
}

// DeleteStaleOpenFlareNetworkQualityMatrixBefore removes matrix rows not updated since cutoff.
func DeleteStaleOpenFlareNetworkQualityMatrixBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, errors.New(errDatabaseNotInitialized)
	}
	res := conn.Where("updated_at < ?", cutoff.UTC()).Delete(&model.OpenFlareNetworkQualityMatrix{})
	return res.RowsAffected, res.Error
}
