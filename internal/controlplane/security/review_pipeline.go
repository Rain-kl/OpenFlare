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
		release         int64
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
			reviews[ip] = &store.AssessmentRow{RemoteAddr: ip.String(), HTTPChecked: new(int), UnattributedHits: new(int), ModelVersion: "behavior-episodes/v5"}
		}
		row := reviews[ip]
		row.Observed++
		// Candidates without a usable projection (including conflicted
		// reports) stay unknown. Never count a missing status as a clean check.
		candidate := behavior.ProbeCandidate(r.StatusCode) || r.StatusCode < 100 || r.StatusCode > 599
		if candidate {
			row.HTTPUnknown++
		}
		s, ok := logstore.ProjectStored(r)
		if !ok || s.StartedAtUnixUs < now-reviewWindow.Microseconds() {
			continue
		}
		key := identity{id: s.RequestID}
		if key.id == "" {
			key.row = s.LegacyID
		}
		x := sample{s, r.ClientIPSource, r.SitePayloadChecksum, r.SiteReleaseSequence}
		if prev, exists := seen[key]; exists {
			if prev.signal.LegacyID == 0 && s.LegacyID == 0 {
				prev.signal.NodeID = s.NodeID
			}
			if prev == x {
				row.Observed--
				if candidate {
					row.HTTPUnknown--
				}
			} else {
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
		sig := x.signal
		row := reviews[sig.IP]
		// Preserve separately verified WAF evidence even without a response.
		if !sig.AttackRule && (sig.StatusCode < 100 || sig.StatusCode > 599) {
			continue
		}
		if behavior.CanInspectProbe(sig) {
			(*row.HTTPChecked)++
			row.HTTPUnknown--
		}
		if sig.LegacyID == 0 {
			row.Eligible++
		}
		signals = append(signals, sig)
	}
	return signals
}

func scoreRequestsAt(ctx context.Context, requests []m.NodeAccessLog, cutoff int64) ([]store.AssessmentRow, error) {
	reviews := make(map[netip.Addr]*store.AssessmentRow)
	signals := reviewSignals(requests, cutoff, reviews)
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
		if e.Scenario == behavior.HTTPProbe {
			// A catalogue change can produce many missing links. Retain the
			// finding for review without treating it as a proven incident.
			row.HTTPHits++
			row.LastHitUs = max(row.LastHitUs, e.EndedAt.UnixMicro())
			return
		}
		if e.Scenario != behavior.ScanScenario {
			// Repeated WAF hits already contribute via primary decisions.
			// Rate limiting alone is not evidence of malicious activity.
			row.SeriesHits++
			return
		}
		row.ScanHits++
		if e.SiteRouteID == 0 {
			(*row.UnattributedHits)++
		}
		if e.Unverified {
			row.LegacyHits++
		} else {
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
		row.LastHitUs = max(row.LastHitUs, hit.at)
	}
	out := make([]store.AssessmentRow, 0, len(reviews))
	// Record publication time separately from this sweep's event cutoff.
	assessed := time.Now().UTC().UnixMicro()
	for _, r := range reviews {
		r.AssessedUs = assessed
		out = append(out, *r)
	}
	return out, nil
}
