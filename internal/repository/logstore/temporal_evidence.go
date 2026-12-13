// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm/clause"
)

var errTemporalFact = errors.New("invalid temporal evidence")

func validateTemporal(rows []m.TemporalEvidence) error {
	for i := range rows {
		r := &rows[i]
		r.LoggedAt = logTimestamp(r.LoggedAt)
		ip, err := netip.ParseAddr(r.RemoteAddr)
		if err != nil || ip.Zone() != "" || ip.Unmap().String() != r.RemoteAddr || !deliveryDigest.MatchString(r.EvidenceID) ||
			r.StartedAtUnixUs <= 0 || r.StartedAtUnixUs > r.LoggedAt.UnixMicro() || r.AvailableAtUnixUs < r.LoggedAt.UnixMicro() ||
			(r.SiteRouteID == 0 && r.Scenario != m.PathScanScenario) || r.Host == "" || r.NodeID == "" || r.Scenario == "" || r.ScenarioVersion == "" || !validLinks(r) {
			return errTemporalFact
		}
	}
	return nil
}

func validLinks(r *m.TemporalEvidence) bool {
	const maxLinks = 16
	ids := strings.Split(r.RequestIDs, ",")
	if len(ids) < 2 || len(ids) > maxLinks || len(ids) > int(r.EventCount) {
		return false
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if !deliveryID.MatchString(id) || id == "00000000000000000000000000000000" {
			return false
		}
		seen[id] = struct{}{}
	}
	return len(seen) == len(ids)
}

func (s *gormLogStore) BatchInsertTemporal(ctx context.Context, rows []m.TemporalEvidence) error {
	if len(rows) == 0 {
		return nil
	}
	if err := s.ensureWritable(ctx); err != nil {
		return err
	}
	if err := validateTemporal(rows); err != nil {
		return err
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&rows, MaxAccessBatchItems).Error
}

func (s *gormLogStore) TemporalRange(ctx context.Context) (time.Time, time.Time, error) {
	return gormMigrationRange(ctx, s.db, "logged_at", m.TemporalEvidence{}, func(v *m.TemporalEvidence) time.Time { return v.LoggedAt })
}

func temporalStatement(q m.TemporalQuery, ch bool) (string, []any, error) {
	const maxPage = 1000
	if q.Limit <= 0 || q.Limit > maxPage || (!q.Before.IsZero() && !deliveryDigest.MatchString(q.BeforeID)) || (q.RequestID != "" && !deliveryID.MatchString(q.RequestID)) {
		return "", nil, errTemporalFact
	}
	row := m.TemporalEvidence{}
	stmt := "SELECT " + row.InsertColumns() + " FROM " + row.TableName() + " WHERE 1=1"
	var args []any
	add := func(clause string, val any) { stmt += " AND " + clause; args = append(args, val) }
	param := "?"
	stamp := func(t time.Time) any { return t.UTC() }
	if ch {
		param = chLogTimeParam
		stamp = func(t time.Time) any { return chLogTimeBoundary(t) }
	}
	if !q.Since.IsZero() {
		add("logged_at >= "+param, stamp(q.Since))
	}
	if !q.Until.IsZero() {
		add("logged_at < "+param, stamp(q.Until))
	}
	if !q.AsOf.IsZero() {
		add("available_at_unix_us <= ?", q.AsOf.UnixMicro())
	}
	if q.RemoteAddr != "" {
		add("remote_addr = ?", q.RemoteAddr)
	}
	// An exact host always carries its route, including the unmatched route 0.
	if q.SiteRouteID != 0 || q.Host != "" {
		add("site_route_id = ?", q.SiteRouteID)
	}
	if q.Host != "" {
		add("host = ?", q.Host)
	}
	if q.RequestID != "" {
		add("request_ids LIKE ?", "%"+q.RequestID+"%")
	}
	if !q.Before.IsZero() {
		stmt += " AND (logged_at,evidence_id) < (" + param + ",?)"
		args = append(args, stamp(q.Before), q.BeforeID)
	}
	stmt += " ORDER BY logged_at DESC,evidence_id DESC"
	if ch {
		// A retry can land twice before a merge. Keep the earliest known
		// observation instead of rewriting a historical availability time.
		stmt += ",available_at_unix_us ASC LIMIT 1 BY logged_at,evidence_id"
	}
	return stmt + " LIMIT ?", append(args, q.Limit), nil
}

func (s *gormLogStore) TemporalEvidence(ctx context.Context, q m.TemporalQuery) ([]m.TemporalEvidence, error) {
	sql, args, err := temporalStatement(q, false)
	if err != nil {
		return nil, err
	}
	var rows []m.TemporalEvidence
	if err := s.db.WithContext(ctx).Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, validateTemporal(rows)
}
