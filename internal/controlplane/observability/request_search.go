// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// RequestPage counts requests, not security events.
type RequestPage struct {
	Trend       []m.NodeAccessLogIPTrend
	StepSeconds int64
	Rows        []*model.OpenFlareAccessLog
	Total       int64
	IPs         int64
}

// SearchRequests resolves an optional event on the same backend as the
// parent lookup. A lookup key never replaces a scope, time or action filter.
func SearchRequests(ctx context.Context, q model.OpenFlareAccessLogQuery, eventID string, withTrend bool) (RequestPage, error) {
	var result RequestPage
	st, err := logstore.Active(ctx)
	if err != nil {
		return result, err
	}
	if eventID != "" {
		id, err := st.AccessLogs.RequestIDByEvent(ctx, eventID)
		if err != nil {
			return result, err
		}
		if !protocol.ValidLogID(id) || (q.RequestID != "" && q.RequestID != id) {
			return result, nil
		}
		q.RequestID = id
	}
	if q.RequestID != "" {
		// Never silently select one of multiple physical parents.
		if q.Page != 0 {
			return result, nil
		}
		const uniqueLimit = 2
		q.PageSize = uniqueLimit
	}
	rows, err := st.AccessLogs.List(ctx, q)
	if err != nil {
		return result, err
	}
	if q.RequestID != "" {
		return exactRequestPage(rows, eventID)
	}
	result.Total, result.IPs, _, err = st.AccessLogs.Count(ctx, q)
	if err != nil {
		return RequestPage{}, err
	}
	if withTrend {
		result.StepSeconds = requestTrendStep(q)
		result.Trend, err = st.AccessLogs.IPTrend(ctx, q, result.StepSeconds)
		if err != nil {
			return RequestPage{}, err
		}
	}
	result.Rows = rows
	return result, nil
}

func requestTrendStep(q model.OpenFlareAccessLogQuery) int64 {
	const resolution = 60
	const bucketUnit = resolution * time.Minute
	units := max(1, (q.Until.Sub(q.Since)+bucketUnit-1)/bucketUnit)
	return int64(units) * secondsPerMinute
}

func exactRequestPage(rows []*model.OpenFlareAccessLog, eventID string) (RequestPage, error) {
	if len(rows) > 1 {
		return RequestPage{}, errors.New("ambiguous request identity")
	}
	if len(rows) == 0 || eventID != "" && !slices.ContainsFunc(rows[0].SecurityEvents, func(e m.RequestSecurityEvent) bool { return e.EventID == eventID }) {
		return RequestPage{}, nil
	}
	result := RequestPage{Total: 1, Rows: rows}
	if rows[0].RemoteAddr != "" {
		result.IPs = 1
	}
	return result, nil
}
