// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

type detailPolicy struct {
	scope      string
	retention  time.Duration
	reportedAt time.Time
}

func readDetailPolicy(ctx context.Context, reportedAt time.Time) detailPolicy {
	if config.Config != nil && config.Config.DemoMode {
		return detailPolicy{}
	}
	// Share the heartbeat budget; optional policy reads cannot consume it all.
	const policyBudget = 40 * time.Millisecond
	lookup, cancel := context.WithTimeout(ctx, policyBudget)
	defer cancel()
	ttl := settings.RequestDetailRetention(lookup)
	if ttl <= 0 || lookup.Err() != nil {
		return detailPolicy{}
	}
	return detailPolicy{scope: "security_v1", retention: ttl, reportedAt: reportedAt}
}

func (p detailPolicy) attach(in *protocol.AccessLogDetails, b *protocol.AccessLogBatch, rows []*model.OpenFlareAccessLog) {
	if in == nil || p.retention <= 0 {
		return
	}
	now := time.Now()
	for _, r := range rows {
		// Never infer ownership from a hostname or from a previous release.
		if r.SiteRouteID == 0 || r.SiteReleaseSequence <= 0 || r.SitePayloadChecksum == "" || r.DetailState != string(protocol.DetailCollected) {
			continue
		}
		projection := in.Projection(b, r.RequestID)
		if projection == "" {
			continue
		}
		// Neither a future Edge clock nor transport delays may extend the
		// lifetime. A replay skips this path once the receipt is committed.
		anchor := r.LoggedAt
		if p.reportedAt.Before(anchor) {
			anchor = p.reportedAt
		}
		if issued := time.Unix(b.IssuedAt, 0); issued.Before(anchor) {
			anchor = issued
		}
		expiry := anchor.Add(p.retention)
		if !expiry.After(now) || !expiry.After(r.LoggedAt) {
			continue
		}
		r.PendingDetail = &analytics.PendingRequestDetail{Projection: projection, ExpiresAtUnixUs: expiry.UnixMicro()}
	}
}
