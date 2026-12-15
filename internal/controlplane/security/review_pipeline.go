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

	triggers := make(map[string]int64)
	// Live evidence is immutable. Replay recomputes the review snapshot only,
	// preserving the first availability of real-time findings.
	if err := behavior.Replay(ctx, signals, func(e behavior.Evidence) {
		// Request IDs are unique across the page. The last retained link
		// identifies the trigger even when the earlier links were trimmed.
		triggers[e.RequestIDs[len(e.RequestIDs)-1]] = e.StartedAt.UnixMicro()
	}); err != nil {
		return nil, err
	}

	// Replay leaves each scope in event order, including equal-time requests.
	for start := 0; start < len(signals); {
		ip := signals[start].IP
		end := start + 1
		for end < len(signals) && signals[end].IP == ip {
			end++
		}
		row := reviews[ip]
		eval := evaluateIP(signals[start:end], triggers, cutoff)
		row.Score = eval.score
		row.Episodes = eval.episodes
		row.LastHitUs = eval.lastHitUs
		row.MixedTraffic = eval.mixedTraffic
		row.SignalsJSON = eval.signalsJSON
		start = end
	}

	out := make([]store.AssessmentRow, 0, len(reviews))
	// Publish even sources without eligible requests, separately from the sweep cutoff.
	assessed := time.Now().UTC().UnixMicro()
	for _, row := range reviews {
		row.AssessedUs = assessed
		out = append(out, *row)
	}
	return out, nil
}
