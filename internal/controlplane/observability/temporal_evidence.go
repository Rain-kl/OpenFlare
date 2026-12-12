// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"errors"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// TemporalObservations is a bounded investigation read. Event time and
// first availability must both fall on the permitted side of the cutoff.
func TemporalObservations(ctx context.Context, q m.TemporalQuery) ([]m.TemporalEvidence, bool, error) {
	const (
		timeout   = 8 * time.Second
		page      = 8
		maxWindow = 31 * 24 * time.Hour
	)
	if q.RemoteAddr == "" || q.Since.IsZero() || !q.Since.Before(q.Until) || q.Until.Sub(q.Since) > maxWindow || q.Until.After(time.Now()) {
		return nil, false, errors.New("invalid temporal scope")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	st, err := logstore.Active(ctx)
	if err != nil {
		return nil, false, err
	}
	q.Limit = page + 1
	q.AsOf = q.Until
	rows, err := st.AccessLogs.TemporalEvidence(ctx, q)
	if err != nil {
		return nil, false, err
	}
	if len(rows) > page {
		return rows[:page], true, nil
	}
	return rows, false, nil
}
