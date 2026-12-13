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
const (
	ScanScenario     = m.PathScanScenario
	minProbeFamilies = 2
	minPairRounds    = 6
)

// Conservative review thresholds, not WAF rules. An unsuccessful request or
// repeated retries of one URL alone cannot satisfy either condition.
type scanPolicy struct {
	evicted                          func()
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
	case 400, 403, 404:
		return (s.Path == "/" && s.LegacyID == 0) || probeFamily(s.Path) != ""
	case 401:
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

func legacyNode(s logstore.RequestSignal) string {
	if s.LegacyID != 0 {
		return s.NodeID
	}
	return ""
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

type pairWindow struct {
	head     pairMember
	lastPair int64
	rounds   []probeRound
}

type pairMember struct {
	at   int64
	id   string
	root bool
}

type probeRound struct {
	first, last pairMember
}

func (p scanPolicy) Run(ctx context.Context, in <-chan logstore.RequestSignal, emit func(Evidence)) error {
	windows, err := simplelru.NewLRU[scanScope, *scanWindow](maxBuckets, nil)
	if err != nil {
		return err
	}
	// A flood of failed home page checks must not displace short scans.
	paired, err := simplelru.NewLRU[scanScope, *pairWindow](maxBuckets, nil)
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
			key := scanScope{site: s.SiteRouteID, host: s.Host, ip: s.IP, legacyNode: legacyNode(s)}
			if s.LegacyID == 0 && s.StatusCode != 401 && (s.Path == "/" || probeFamily(s.Path) == "secrets") {
				w, found := paired.Get(key)
				if !found {
					w = &pairWindow{}
					if paired.Add(key, w) && p.evicted != nil {
						p.evicted()
					}
				}
				if e, ok := p.observePair(w, s); ok {
					emit(e)
				}
			}
			if s.Path == "/" && s.StatusCode != 421 {
				continue
			}
			w, found := windows.Get(key)
			if !found {
				w = &scanWindow{}
				if windows.Add(key, w) && p.evicted != nil {
					p.evicted()
				}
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
	if (probes < p.minProbes || len(families) < minProbeFamilies) && (rejected < p.minRejected || len(paths) < p.minPaths) {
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

// observePair looks for separated visits to both a service root and a
// sensitive configuration resource. A single missing file, one busy window,
// or a stream of retries of just one path never makes a recurrent finding.
func (p scanPolicy) observePair(w *pairWindow, s logstore.RequestSignal) (Evidence, bool) {
	const horizon = 24 * time.Hour
	current := pairMember{at: s.StartedAtUnixUs, id: s.RequestID, root: s.Path == "/"}
	for len(w.rounds) > 0 && current.at-w.rounds[0].first.at >= horizon.Microseconds() {
		w.rounds = w.rounds[1:]
	}
	if w.lastPair != 0 && current.at-w.lastPair < p.window.Microseconds() {
		return Evidence{}, false
	}
	first := w.head
	if first.id == "" || first.root == current.root || current.at-first.at >= p.window.Microseconds() {
		w.head = current
		return Evidence{}, false
	}
	w.head = pairMember{}
	w.lastPair = current.at
	w.rounds = append(w.rounds, probeRound{first, current})
	if len(w.rounds) < minPairRounds {
		return Evidence{}, false
	}
	e := Evidence{NodeID: s.NodeID, SiteRouteID: s.SiteRouteID, Host: s.Host, IP: s.IP, Scenario: ScanScenario, Version: "1.1",
		StartedAt: time.UnixMicro(w.rounds[0].first.at).UTC(), EndedAt: time.UnixMicro(current.at).UTC(),
		Count: 2 * minPairRounds, pairCount: minPairRounds}
	for _, r := range w.rounds[max(0, len(w.rounds)-maxLinks/2):] {
		e.RequestIDs = append(e.RequestIDs, r.first.id, r.last.id)
	}
	w.rounds = nil
	e.identify()
	return e, true
}

// ScanPeaks measures activity around verified scan findings.
// Replay already ordered and deduplicated these rows. Count ordinary requests
// both before and after the finding: their order should not inflate a score.
func ScanPeaks(rows []logstore.RequestSignal, scans []Evidence) map[netip.Addr]int {
	if len(scans) == 0 {
		return nil
	}
	type source struct {
		ip   netip.Addr
		host string
		site uint64
	}
	bySource := make(map[source][]*logstore.RequestSignal)
	for _, e := range scans {
		bySource[source{e.IP, e.Host, e.SiteRouteID}] = nil
	}
	for i := range rows {
		s := &rows[i]
		k := source{s.IP, s.Host, s.SiteRouteID}
		if _, ok := bySource[k]; ok && s.LegacyID == 0 {
			bySource[k] = append(bySource[k], s)
		}
	}
	p := defaultScan()
	peaks := make(map[netip.Addr]int)
	for _, e := range scans {
		observations := bySource[source{e.IP, e.Host, e.SiteRouteID}]
		start := e.EndedAt
		if e.pairCount > 0 {
			start = e.StartedAt
		}
		after := start.Add(-p.window).UnixMicro()
		first := sort.Search(len(observations), func(i int) bool {
			return observations[i].StartedAtUnixUs > after
		})
		until := e.EndedAt.Add(p.window).UnixMicro()
		last := sort.Search(len(observations), func(i int) bool { return observations[i].StartedAtUnixUs >= until })
		if last > first {
			peaks[e.IP] = max(peaks[e.IP], p.scanScore(e, observations[first:last]))
		}
	}
	return peaks
}

type pathCounts struct {
	paths       map[string]int
	total, most int
}

func (c *pathCounts) add(path string) {
	if c.paths == nil {
		c.paths = make(map[string]int)
	}
	c.total++
	c.paths[path]++
	c.most = max(c.most, c.paths[path])
}

// Only the sensitive half of each pair counts. The other half corroborates
// the sequence, so a recurring check alone cannot exceed 50 points.
func (p scanPolicy) scanScore(e Evidence, observations []*logstore.RequestSignal) int {
	if e.pairCount > 0 {
		return 100 * e.pairCount / len(observations)
	}
	var misdirected, probes pathCounts
	families := make(map[string]int)
	confirmed := 0
	for _, s := range observations {
		if !p.Accept(*s) {
			continue
		}
		if s.SiteRouteID == 0 && s.StatusCode == 421 {
			misdirected.add(s.Path)
		}
		// Repeated authentication challenges do not establish intensity.
		if f := probeFamily(s.Path); f != "" && s.StatusCode != 401 {
			probes.add(s.Path)
			families[f]++
			if families[f] == p.minProbes {
				confirmed++
			}
		}
	}
	// Discount the trigger volume or busiest retry path, whichever is
	// larger. The two signals overlap, so never add them.
	count := 0
	if len(misdirected.paths) >= p.minPaths {
		count = max(count, misdirected.total-max(p.minRejected, misdirected.most))
	}
	if confirmed >= minProbeFamilies {
		count = max(count, probes.total-max(p.minRejected, probes.most))
	}
	return 100 * count / len(observations)
}
