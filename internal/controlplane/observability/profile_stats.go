// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// ProfileStats describes one observed address in a fixed request window.
type ProfileStats struct {
	Summary      m.OpenFlareAccessLogTrafficSummary
	Timeline     RequestPage
	Hosts, Paths []m.ProfileRank
}

// IPProfileStats keeps original address spellings separate, like IPSummaries.
// No prefix match and no open-ended query may broaden an address drill-down.
func IPProfileStats(ctx context.Context, q model.OpenFlareAccessLogQuery) (ProfileStats, error) {
	a, err := netip.ParseAddr(q.RemoteAddr)
	const maxWindow = 30 * 24 * time.Hour
	if err != nil || a.Zone() != "" || q.Since.IsZero() || !q.Since.Before(q.Until) || q.Until.Sub(q.Since) > maxWindow {
		return ProfileStats{}, errors.New("invalid profile statistics scope")
	}
	q.ExactRemoteAddr = true
	st, err := logstore.Active(ctx)
	if err != nil {
		return ProfileStats{}, err
	}
	var result ProfileStats
	result.Summary, err = st.AccessLogs.TrafficSummary(ctx, q)
	if err != nil {
		return ProfileStats{}, err
	}
	result.Timeline.StepSeconds = requestTrendStep(q)
	result.Timeline.Trend, err = st.AccessLogs.IPTrend(ctx, q, result.Timeline.StepSeconds)
	if err != nil {
		return ProfileStats{}, err
	}
	result.Hosts, err = st.AccessLogs.ProfileRanks(ctx, q, "host")
	if err != nil {
		return ProfileStats{}, err
	}
	result.Paths, err = st.AccessLogs.ProfileRanks(ctx, q, "path")
	if err != nil {
		return ProfileStats{}, err
	}
	return result, nil
}
