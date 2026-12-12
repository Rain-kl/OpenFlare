// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

type attachment struct {
	index  int
	detail *m.PendingRequestDetail
}

// Keep projections out of receipt hashing, reconciliation and the fact insert.
// Only the fresh writer may attempt the optional write, never a replayer.
func detachDetails(rows []m.NodeAccessLog) []attachment {
	var out []attachment
	for i := range rows {
		if p := rows[i].PendingDetail; p != nil {
			rows[i].PendingDetail = nil
			if len(out) < maxDetailRows {
				out = append(out, attachment{i, p})
			}
		}
	}
	return out
}

// The receipt has already committed. Re-enter the cutover fence for the same
// backend, binding to server-assigned IDs from the just-committed rows. A
// missing or ambiguous result must never trigger retries or revoke the ACK.
func persistOptionalDetails(ctx context.Context, d AccessDelivery, backend string, rows []m.NodeAccessLog, pending []attachment) {
	const budget = time.Second
	batch := make([]m.RequestDetail, 0, len(pending))
	now := time.Now().UnixMicro()
	for _, a := range pending {
		r := fromAnalyticsNodeAccessLogs(rows[a.index : a.index+1])[0]
		p := a.detail
		if p.ExpiresAtUnixUs <= now || !detailEligible(r) {
			continue
		}
		batch = append(batch, m.RequestDetail{
			AccessLogID: r.ID, LoggedAt: r.LoggedAt, RequestID: r.RequestID, NodeID: r.NodeID, SiteRouteID: r.SiteRouteID,
			SiteReleaseSequence: r.SiteReleaseSequence, SitePayloadChecksum: r.SitePayloadChecksum,
			Projection: p.Projection, ExpiresAtUnixUs: p.ExpiresAtUnixUs,
		})
	}
	if len(batch) == 0 {
		return
	}
	work, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	err := WriteActive(work, func(inner context.Context, st *Store) error {
		name, err := st.Status.ActiveDatabase(inner)
		if err != nil || name != backend {
			return ErrRequestDetailUnavailable
		}
		if err := requireCommitted(inner, d); err != nil {
			return err
		}
		return st.AccessLogs.BatchInsertRequestDetails(inner, batch)
	})
	if err != nil {
		logger.WarnF(ctx, "[OpenFlare] request detail batch unconfirmed (%d attachments)", len(batch))
	}
}
