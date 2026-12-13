// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/behavior"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

type reviewHit struct {
	ip   netip.Addr
	site uint64
	host string
	at   int64
}

// Normalize a bounded page before fan-out. Duplicate reports on two nodes
// count once; conflicting identities contribute to neither detector.
func reviewSignals(rows []m.NodeAccessLog, now int64, reviews map[netip.Addr]*store.AssessmentRow) []logstore.RequestSignal {
	type sample struct {
		signal          logstore.RequestSignal
		origin, version string
	}
	type identity struct {
		id  string
		row uint64
	}
	seen := make(map[identity]sample)
	for i := range rows {
		r := &rows[i]
		ip, err := netip.ParseAddr(r.RemoteAddr)
		if err != nil || r.LoggedAt.UnixMicro() > now {
			continue
		}
		ip = ip.Unmap()
		if reviews[ip] == nil {
			reviews[ip] = &store.AssessmentRow{RemoteAddr: ip.String(), AssessedUs: now, ModelVersion: "behavior-episodes/v3"}
		}
		reviews[ip].Observed++
		s, ok := logstore.ProjectStored(r)
		if !ok || s.StartedAtUnixUs <= now-reviewWindow.Microseconds() {
			continue
		}
		key := identity{id: s.RequestID}
		if key.id == "" {
			key.row = s.LegacyID
		}
		x := sample{s, r.ClientIPSource, r.SitePayloadChecksum}
		if prev, exists := seen[key]; exists {
			if prev.signal.LegacyID == 0 && s.LegacyID == 0 {
				prev.signal.NodeID = s.NodeID
			}
			if prev != x {
				seen[key] = sample{}
			}
			continue
		}
		seen[key] = x
	}
	signals := make([]logstore.RequestSignal, 0, len(seen))
	for _, x := range seen {
		if !x.signal.IP.IsValid() {
			continue
		}
		if x.signal.LegacyID == 0 {
			reviews[x.signal.IP].Eligible++
		}
		signals = append(signals, x.signal)
	}
	slices.SortFunc(signals, func(a, b logstore.RequestSignal) int {
		return cmp.Or(cmp.Compare(a.StartedAtUnixUs, b.StartedAtUnixUs), cmp.Compare(a.RequestID, b.RequestID), cmp.Compare(a.LegacyID, b.LegacyID))
	})
	return signals
}

func scoreRequests(ctx context.Context, requests []m.NodeAccessLog) ([]store.AssessmentRow, error) {
	reviews := make(map[netip.Addr]*store.AssessmentRow)
	signals := reviewSignals(requests, time.Now().UTC().UnixMicro(), reviews)
	var hits []reviewHit
	var scans []behavior.Evidence
	for _, s := range signals {
		if s.AttackRule {
			hits = append(hits, reviewHit{s.IP, s.SiteRouteID, s.Host, s.StartedAtUnixUs})
		}
	}
	// Live evidence is immutable. Replay replaces the review snapshot only,
	// preserving the first availability of real-time findings.
	err := behavior.Replay(ctx, signals, func(e behavior.Evidence) {
		row := reviews[e.IP]
		if e.Scenario != behavior.ScanScenario {
			// Repeated WAF hits already contribute via primary decisions.
			// Rate limiting alone is not evidence of malicious activity.
			row.SeriesHits++
			return
		}
		row.ScanHits++
		if e.Unverified {
			row.LegacyHits++
		} else if e.SiteRouteID == 0 {
			scans = append(scans, e)
		}
		hits = append(hits, reviewHit{e.IP, e.SiteRouteID, e.Host, e.EndedAt.UnixMicro()})
	})
	if err != nil {
		return nil, err
	}
	for ip, peak := range behavior.ScanPeaks(signals, scans) {
		reviews[ip].ScanScore = peak
	}
	slices.SortFunc(hits, func(a, b reviewHit) int { return cmp.Compare(a.at, b.at) })
	type scope struct {
		ip   netip.Addr
		site uint64
		host string
	}
	last := make(map[scope]int64)
	for _, hit := range hits {
		k := scope{hit.ip, hit.site, hit.host}
		row := reviews[hit.ip]
		if prev, ok := last[k]; !ok || hit.at-prev >= model.IncidentGap.Microseconds() {
			row.Episodes++
		}
		last[k] = hit.at
		row.LastHitUs = hit.at
	}
	out := make([]store.AssessmentRow, 0, len(reviews))
	for _, r := range reviews {
		out = append(out, *r)
	}
	return out, nil
}
