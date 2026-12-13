// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package behavior

import (
	"context"
	"crypto/sha256"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/golang-lru/v2/simplelru"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// ScanScenario identifies a multi-path probe in live evidence and review snapshots.
const ScanScenario = m.PathScanScenario

// Conservative review thresholds, not WAF rules. An unsuccessful request or
// repeated retries of one URL alone cannot satisfy either condition.
type scanPolicy struct {
	window                           time.Duration
	minProbes, minRejected, minPaths int
}

func defaultScan() scanPolicy {
	return scanPolicy{window: 5 * time.Minute, minProbes: 6, minRejected: 32, minPaths: 8}
}

// Group related endpoints so spelling variants and retries are not treated
// as probes of unrelated applications.
func probeFamily(path string) string {
	switch {
	case path == "/.env", strings.HasPrefix(path, "/.env."), strings.HasPrefix(path, "/.git/"):
		return "secrets"
	case strings.HasPrefix(path, "/boaform/"):
		return "device"
	case path == "/admin/config.php":
		return "admin"
	case strings.HasPrefix(path, "/citrix/"):
		return "citrix"
	case strings.HasPrefix(path, "/owa/"), strings.HasPrefix(path, "/mail/owa/"), strings.HasPrefix(path, "/microsoft-server-activesync"), strings.HasPrefix(path, "/clientwebservice/"):
		return "mail"
	}
	return ""
}

func (scanPolicy) Accept(s logstore.RequestSignal) bool {
	if !strings.HasPrefix(s.Path, "/") {
		return false
	}
	switch s.StatusCode {
	case 421:
		return true
	case 400, 401, 403, 404:
		return probeFamily(s.Path) != ""
	}
	return false
}

type scanScope struct {
	site uint64
	host string
	ip   netip.Addr
	// Never combine unverified observations across reporting nodes.
	legacyNode string
}

type visit struct {
	at       int64
	id       string
	path     [32]byte
	family   string
	rejected bool
}

type scanWindow struct {
	visits  []visit
	lastHit int64
}

func (p scanPolicy) Run(ctx context.Context, in <-chan logstore.RequestSignal, emit func(Evidence)) error {
	windows, err := simplelru.NewLRU[scanScope, *scanWindow](maxBuckets, nil)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case s, ok := <-in:
			if !ok {
				return nil
			}
			key := scanScope{site: s.SiteRouteID, host: s.Host, ip: s.IP}
			if s.LegacyID != 0 {
				key.legacyNode = s.NodeID
			}
			w, found := windows.Get(key)
			if !found {
				w = &scanWindow{}
				windows.Add(key, w)
			}
			if e, ok := p.observe(w, s); ok {
				emit(e)
			}
		}
	}
}

func (p scanPolicy) observe(w *scanWindow, s logstore.RequestSignal) (Evidence, bool) {
	const maxVisits = 64
	at := s.StartedAtUnixUs
	for len(w.visits) > 0 && (at-w.visits[0].at >= p.window.Microseconds() || len(w.visits) >= maxVisits) {
		w.visits = w.visits[1:]
	}
	w.visits = append(w.visits, visit{at: at, id: s.RequestID, path: sha256.Sum256([]byte(s.Path)), family: probeFamily(s.Path), rejected: s.StatusCode == 421})
	count := len(w.visits)
	if count > maxVisits || count < p.minProbes || w.lastHit != 0 && at-w.lastHit < p.window.Microseconds() {
		return Evidence{}, false
	}
	rejected, probes := 0, 0
	paths := make(map[[32]byte]struct{})
	families := make(map[string]struct{})
	for _, v := range w.visits {
		if v.rejected {
			rejected++
			paths[v.path] = struct{}{}
		}
		if v.family != "" {
			probes++
			families[v.family] = struct{}{}
		}
	}
	if (probes < p.minProbes || len(families) < 2) && (rejected < p.minRejected || len(paths) < p.minPaths) {
		return Evidence{}, false
	}
	w.lastHit = at
	e := Evidence{NodeID: s.NodeID, SiteRouteID: s.SiteRouteID, Host: s.Host, IP: s.IP, Scenario: ScanScenario, Version: "1.0", StartedAt: time.UnixMicro(w.visits[0].at).UTC(), EndedAt: time.UnixMicro(at).UTC(), Count: int32(count), Unverified: s.LegacyID != 0}
	if !e.Unverified {
		for _, v := range w.visits[max(0, len(w.visits)-maxLinks):] {
			e.RequestIDs = append(e.RequestIDs, v.id)
		}
		e.identify()
	}
	return e, true
}

// ScanPeaks measures unmatched 421 activity around confirmed scan findings.
// Replay already ordered and deduplicated these rows. Count ordinary requests
// both before and after the finding: their order should not inflate a score.
func ScanPeaks(rows []logstore.RequestSignal, scans []Evidence) map[netip.Addr]int {
	if len(scans) == 0 {
		return nil
	}
	type source struct {
		ip   netip.Addr
		host string
	}
	bySource := make(map[source][]*logstore.RequestSignal)
	for _, e := range scans {
		bySource[source{e.IP, e.Host}] = nil
	}
	for i := range rows {
		s := &rows[i]
		k := source{s.IP, s.Host}
		if _, ok := bySource[k]; ok && s.LegacyID == 0 {
			bySource[k] = append(bySource[k], s)
		}
	}
	p := defaultScan()
	peaks := make(map[netip.Addr]int)
	for _, e := range scans {
		observations := bySource[source{e.IP, e.Host}]
		after := e.EndedAt.Add(-p.window).UnixMicro()
		first := sort.Search(len(observations), func(i int) bool {
			return observations[i].StartedAtUnixUs > after
		})
		until := e.EndedAt.Add(p.window).UnixMicro()
		paths := make(map[string]int)
		total, rejected, most := 0, 0, 0
		for _, s := range observations[first:] {
			if s.StartedAtUnixUs >= until {
				break
			}
			total++
			// A routed 421 can be an origin configuration issue. Include
			// ordinary traffic in the denominator, never as scan activity.
			if s.SiteRouteID == 0 && s.StatusCode == 421 && p.Accept(*s) {
				rejected++
				paths[s.Path]++
				most = max(most, paths[s.Path])
			}
		}
		if rejected > p.minRejected && len(paths) >= p.minPaths {
			// Discount the trigger volume or the busiest retry path, whichever
			// is larger. This is review priority, not a probability.
			score := 100 * (rejected - max(p.minRejected, most)) / total
			peaks[e.IP] = max(peaks[e.IP], score)
		}
	}
	return peaks
}
