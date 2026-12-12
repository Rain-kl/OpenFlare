// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"errors"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// SecurityIncidents requires a bounded scan. Read one extra row for the next
// page indicator instead of rerunning the window query solely for a count.
func SecurityIncidents(ctx context.Context, q model.IncidentQuery) ([]model.SecurityIncident, bool, error) {
	const timeout = 8 * time.Second
	const maxWindow = 24 * time.Hour
	const maxPage = 10000
	const maxSize = 200
	if q.Since.IsZero() || q.Until.IsZero() || !q.Since.Before(q.Until) || q.Until.Sub(q.Since) > maxWindow || q.ActiveSince.IsZero() {
		return nil, false, errors.New("invalid incident window")
	}
	if q.Page < 0 || q.Page > maxPage || q.PageSize < 1 || q.PageSize > maxSize {
		return nil, false, errors.New("invalid incident window")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	st, err := logstore.Active(ctx)
	if err != nil {
		return nil, false, err
	}
	rows, err := st.AccessLogs.SecurityIncidents(ctx, q)
	if err != nil {
		return nil, false, err
	}
	if len(rows) > q.PageSize {
		return rows[:q.PageSize], true, nil
	}
	return rows, false, nil
}

// SiteObservations reports grouped activity only; the caller must join against
// the current site inventory by authoritative route ID, never by host text.
func SiteObservations(ctx context.Context, until time.Time, limit int) ([]model.SiteObservations, error) {
	st, err := logstore.Active(ctx)
	if err != nil {
		return nil, err
	}
	return st.AccessLogs.SiteObservations(ctx, until, limit)
}
