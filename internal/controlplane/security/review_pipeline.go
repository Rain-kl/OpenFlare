// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"context"
	"net/netip"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/behavior"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// Normalize a bounded page before fan-out. Duplicate reports on two nodes
// count once; conflicting identities contribute to neither detector.
func reviewSignals(rows []m.NodeAccessLog, now int64, reviews map[netip.Addr]*store.AssessmentRow) []logstore.RequestSignal {
	type sample struct {
		signal          logstore.RequestSignal
		origin, version string
		release         int64
	}
	seen := make(map[string]sample)
	for i := range rows {
		r := &rows[i]
		ip, err := netip.ParseAddr(r.RemoteAddr)
		if err != nil || r.LoggedAt.UnixMicro() > now {
			continue
		}
		ip = ip.Unmap()
		if reviews[ip] == nil {
			reviews[ip] = &store.AssessmentRow{RemoteAddr: ip.String(), SignalsJSON: "[]", ModelVersion: ThreatModelVersion}
		}
		row := reviews[ip]
		row.Observed++
		s, ok := logstore.ProjectRequest(r)
		if !ok || s.StartedAtUnixUs < now-reviewWindow.Microseconds() {
			continue
		}
		x := sample{s, r.ClientIPSource, r.SitePayloadChecksum, r.SiteReleaseSequence}
		if prev, exists := seen[s.RequestID]; exists {
			prev.signal.NodeID = s.NodeID
			if prev == x {
				row.Observed--
			} else {
				seen[s.RequestID] = sample{}
			}
			continue
		}
		seen[s.RequestID] = x
	}
	signals := make([]logstore.RequestSignal, 0, len(seen))
	for _, x := range seen {
		if !x.signal.IP.IsValid() {
			continue
		}
		sig := x.signal
		if !sig.AttackRule && (sig.StatusCode < 100 || sig.StatusCode > 599) {
			continue
		}
		reviews[sig.IP].Eligible++
		signals = append(signals, sig)
	}
	return signals
}

func scoreRequestsAt(ctx context.Context, requests []m.NodeAccessLog, cutoff int64) ([]store.AssessmentRow, error) {
	reviews := make(map[netip.Addr]*store.AssessmentRow)
	signals := reviewSignals(requests, cutoff, reviews)

	signalsByIP := make(map[netip.Addr][]logstore.RequestSignal)
	for _, s := range signals {
		signalsByIP[s.IP] = append(signalsByIP[s.IP], s)
	}

	evidencesByIP := make(map[netip.Addr][]behavior.Evidence)
	// Live evidence is immutable. Replay recomputes the review snapshot only,
	// preserving the first availability of real-time findings.
	if err := behavior.Replay(ctx, signals, func(e behavior.Evidence) {
		evidencesByIP[e.IP] = append(evidencesByIP[e.IP], e)
	}); err != nil {
		return nil, err
	}

	out := make([]store.AssessmentRow, 0, len(reviews))
	// Record publication time separately from this sweep's event cutoff.
	assessed := time.Now().UTC().UnixMicro()
	for ip, row := range reviews {
		eval := evaluateIP(signalsByIP[ip], evidencesByIP[ip], cutoff)
		row.Score = eval.score
		row.Episodes = eval.episodes
		row.LastHitUs = eval.lastHitUs
		row.MixedTraffic = eval.mixedTraffic
		row.SignalsJSON = eval.signalsJSON
		row.AssessedUs = assessed
		out = append(out, *row)
	}
	return out, nil
}
