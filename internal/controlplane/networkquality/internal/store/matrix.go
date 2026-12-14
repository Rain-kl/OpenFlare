// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"strconv"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// UpsertOpenFlareNetworkQualityMatrixBatch atomically upserts 6-tuple quality matrix rows.
func UpsertOpenFlareNetworkQualityMatrixBatch(ctx context.Context, rows []*OpenFlareNetworkQualityMatrix) error {
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}
	written, err := upsertNetworkQualityMatrixTx(conn, rows)
	if err == nil && written > 0 {
		BumpMatrixVersion(ctx)
	}
	return err
}

// ReplaceOpenFlareNetworkQualityMatrixSnapshot atomically updates measured matrix rows and clears
// legacy mixed rows (stats_version < 2), persisted predicted rows, and expired rows in a single transaction.
func ReplaceOpenFlareNetworkQualityMatrixSnapshot(ctx context.Context, rows []*OpenFlareNetworkQualityMatrix, staleCutoff time.Time) (int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	var (
		written int
		pruned  int64
	)
	err := conn.Transaction(func(tx *gorm.DB) error {
		var upsertErr error
		written, upsertErr = upsertNetworkQualityMatrixTx(tx, rows)
		if upsertErr != nil {
			return upsertErr
		}
		cutoff := staleCutoff.UTC()
		res := tx.Where(
			"data_source = ? OR stats_version < ? OR (last_observed_at IS NOT NULL AND last_observed_at < ?) OR (last_observed_at IS NULL AND updated_at < ?)",
			QualityMatrixDataSourcePredicted,
			StatsVersionHist64,
			cutoff,
			cutoff,
		).Delete(&openFlareNetworkQualityMatrixRow{})
		if res.Error != nil {
			return res.Error
		}
		pruned = res.RowsAffected
		return nil
	})
	if err == nil && (written > 0 || pruned > 0) {
		BumpMatrixVersion(ctx)
	}
	return pruned, err
}

func normalizeOptionalUTCTime(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	v := t.UTC().Truncate(time.Microsecond)
	return &v
}

func upsertNetworkQualityMatrixTx(conn *gorm.DB, rows []*OpenFlareNetworkQualityMatrix) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	filtered := make([]*openFlareNetworkQualityMatrixRow, 0, len(rows))
	for _, row := range rows {
		if row == nil || strings.TrimSpace(row.NodeID) == "" || row.ClientASN == 0 {
			continue
		}
		norm := *row
		norm.NodeID = strings.TrimSpace(norm.NodeID)
		norm.ClientCountry = strings.ToUpper(strings.TrimSpace(norm.ClientCountry))
		norm.ClientRegion = strings.ToUpper(strings.TrimSpace(norm.ClientRegion))
		if norm.IPFamily = strings.ToLower(strings.TrimSpace(norm.IPFamily)); norm.IPFamily == "" {
			norm.IPFamily = "unknown"
		}
		if norm.AggregationLevel = strings.ToLower(strings.TrimSpace(norm.AggregationLevel)); norm.AggregationLevel == "" {
			norm.AggregationLevel = QualityAggregationLevelCountry
		}
		if norm.StatsVersion <= 0 {
			norm.StatsVersion = StatsVersionHist64
		}
		norm.ClientASNName = strings.TrimSpace(norm.ClientASNName)
		if strings.TrimSpace(norm.TraceASPath) == "" {
			norm.TraceASPath = "[]"
		}
		if strings.TrimSpace(norm.DataSource) == "" {
			norm.DataSource = QualityMatrixDataSourceMeasured
		}
		if strings.TrimSpace(norm.QualityState) == "" {
			norm.QualityState = QualityStateHealthy
		}
		norm.TCPLastSeenAt = normalizeOptionalUTCTime(norm.TCPLastSeenAt)
		norm.ProbeLastSeenAt = normalizeOptionalUTCTime(norm.ProbeLastSeenAt)
		norm.TraceLastSeenAt = normalizeOptionalUTCTime(norm.TraceLastSeenAt)
		norm.LastObservedAt = normalizeOptionalUTCTime(norm.LastObservedAt)
		filtered = append(filtered, (*openFlareNetworkQualityMatrixRow)(&norm))
	}
	if len(filtered) == 0 {
		return 0, nil
	}
	err := conn.Clauses(clause.OnConflict{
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
	return len(filtered), err
}

// ListOpenFlareNetworkQualityMatrix returns filtered, paginated network quality matrix entries.
func ListOpenFlareNetworkQualityMatrix(ctx context.Context, query MatrixQuery) ([]*OpenFlareNetworkQualityMatrix, int64, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, 0, db.ErrDatabaseNotInitialized
	}
	q := conn.Model(&openFlareNetworkQualityMatrixRow{})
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
			return []*OpenFlareNetworkQualityMatrix{}, 0, nil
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

	var rows []*openFlareNetworkQualityMatrixRow
	if err := q.Order(orderCol + " " + dir + ", id DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return convertRows(rows, func(r *openFlareNetworkQualityMatrixRow) *OpenFlareNetworkQualityMatrix {
		return (*OpenFlareNetworkQualityMatrix)(r)
	}), total, nil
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
func ListOpenFlareNetworkQualityMatrixMeasured(ctx context.Context) ([]*OpenFlareNetworkQualityMatrix, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []*openFlareNetworkQualityMatrixRow
	if err := conn.Where("data_source = ?", QualityMatrixDataSourceMeasured).
		Order("quality_score DESC, effective_rtt_ms ASC").
		Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*OpenFlareNetworkQualityMatrix{}, nil
		}
		return nil, err
	}
	return convertRows(rows, func(r *openFlareNetworkQualityMatrixRow) *OpenFlareNetworkQualityMatrix {
		return (*OpenFlareNetworkQualityMatrix)(r)
	}), nil
}

// ListOpenFlareNetworkQualityMatrixByClientASN returns all measured/predicted node quality rows for a client ASN ordered by score.
func ListOpenFlareNetworkQualityMatrixByClientASN(ctx context.Context, clientASN uint32) ([]*OpenFlareNetworkQualityMatrix, error) {
	if clientASN == 0 {
		return []*OpenFlareNetworkQualityMatrix{}, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []*openFlareNetworkQualityMatrixRow
	if err := conn.Where("client_asn = ?", clientASN).Order("quality_score DESC, effective_rtt_ms ASC").Find(&rows).Error; err != nil {
		if db.IsMissingTableError(err) {
			return []*OpenFlareNetworkQualityMatrix{}, nil
		}
		return nil, err
	}
	return convertRows(rows, func(r *openFlareNetworkQualityMatrixRow) *OpenFlareNetworkQualityMatrix {
		return (*OpenFlareNetworkQualityMatrix)(r)
	}), nil
}
