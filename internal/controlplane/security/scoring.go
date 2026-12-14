// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"cmp"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/behavior"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// ThreatModelVersion identifies the unified temporal semantic threat posture model.
const ThreatModelVersion = "threat-posture/v1"

// Canonical behavioral threat categories aligned with MITRE ATT&CK tactics.
const (
	CategoryAttackBlock  = "attack_block"
	CategoryReconProbing = "recon_probing"
	CategoryClientAbuse  = "client_abuse"
	CategoryRateAbuse    = "rate_abuse"
)

// RiskSignal explains one semantic category's contribution to an IP's threat score.
type RiskSignal struct {
	Category string     `json:"category"`
	Taxonomy string     `json:"taxonomy"`
	Points   int        `json:"points"`
	Episodes int        `json:"episodes"`
	Events   int        `json:"events"`
	Targets  int        `json:"targets,omitempty"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
}

type categorySpec struct {
	name          string
	taxonomy      string
	halfLifeHours float64
	cap           float64
	recurrence    float64
}

var (
	specAttackBlock  = categorySpec{name: CategoryAttackBlock, taxonomy: "T1190", halfLifeHours: 72, cap: 85, recurrence: 16}
	specReconProbing = categorySpec{name: CategoryReconProbing, taxonomy: "T1595", halfLifeHours: 72, cap: 78, recurrence: 14}
	specClientAbuse  = categorySpec{name: CategoryClientAbuse, taxonomy: "T1110", halfLifeHours: 48, cap: 74, recurrence: 12}
	specRateAbuse    = categorySpec{name: CategoryRateAbuse, taxonomy: "T1499", halfLifeHours: 36, cap: 60, recurrence: 12}
)

type signalScope struct {
	site uint64
	host string
}

type timeSpan struct {
	startUs int64
	endUs   int64
}

type scoredEpisode struct {
	lastUs int64
	score  float64
}

type ipEvaluation struct {
	score        int
	episodes     int
	lastHitUs    int64
	mixedTraffic bool
	signals      []RiskSignal
	signalsJSON  string
}

func clusterEvidences(evidences []behavior.Evidence, gapUs int64) map[signalScope][]timeSpan {
	grouped := make(map[signalScope][]behavior.Evidence)
	for _, ev := range evidences {
		k := signalScope{site: ev.SiteRouteID, host: ev.Host}
		grouped[k] = append(grouped[k], ev)
	}
	out := make(map[signalScope][]timeSpan, len(grouped))
	for k, items := range grouped {
		slices.SortFunc(items, func(a, b behavior.Evidence) int {
			return cmp.Or(a.StartedAt.Compare(b.StartedAt), a.EndedAt.Compare(b.EndedAt), cmp.Compare(a.ID, b.ID))
		})
		var spans []timeSpan
		for _, ev := range items {
			sUs, eUs := ev.StartedAt.UnixMicro(), ev.EndedAt.UnixMicro()
			if n := len(spans); n > 0 && sUs-spans[n-1].endUs < gapUs {
				if eUs > spans[n-1].endUs {
					spans[n-1].endUs = eUs
				}
				continue
			}
			spans = append(spans, timeSpan{startUs: sUs, endUs: eUs})
		}
		out[k] = spans
	}
	return out
}

func overlapsAny(spans []timeSpan, startUs, endUs int64) bool {
	for _, sp := range spans {
		if endUs >= sp.startUs && startUs <= sp.endUs {
			return true
		}
	}
	return false
}

func sliceTimeWindow(sigs []logstore.RequestSignal, startUs, untilUs int64) []logstore.RequestSignal {
	first := sort.Search(len(sigs), func(i int) bool { return sigs[i].StartedAtUnixUs >= startUs })
	last := sort.Search(len(sigs), func(i int) bool { return sigs[i].StartedAtUnixUs >= untilUs })
	if last <= first {
		return nil
	}
	return sigs[first:last]
}

func aggregateCategory(spec categorySpec, episodes []scoredEpisode, events, targets int, cutoffUs int64) (float64, *RiskSignal) {
	if len(episodes) == 0 {
		return 0, nil
	}
	var sumDecay, peakDecayed, peakDecay float64
	var lastSeenUs int64
	for _, ep := range episodes {
		ageHours := max(0.0, float64(cutoffUs-ep.lastUs)/float64(time.Hour.Microseconds()))
		decay := math.Pow(2, -ageHours/spec.halfLifeHours)
		decayed := ep.score * decay
		sumDecay += decay
		if decayed > peakDecayed {
			peakDecayed = decayed
			peakDecay = decay
		}
		if ep.lastUs > lastSeenUs {
			lastSeenUs = ep.lastUs
		}
	}
	catScore := min(spec.cap, peakDecayed+spec.recurrence*math.Log(1+max(0.0, sumDecay-peakDecay)))
	var lastSeen *time.Time
	if lastSeenUs > 0 {
		at := time.UnixMicro(lastSeenUs).UTC()
		lastSeen = &at
	}
	sig := &RiskSignal{
		Category: spec.name,
		Taxonomy: spec.taxonomy,
		Points:   min(100, max(0, int(math.Round(catScore)))),
		Episodes: len(episodes),
		Events:   events,
		Targets:  targets,
		LastSeen: lastSeen,
	}
	return catScore, sig
}

func evaluateIP(signals []logstore.RequestSignal, evidences []behavior.Evidence, cutoffUs int64) ipEvaluation {
	gapUs := model.IncidentGap.Microseconds()
	byScope := make(map[signalScope][]logstore.RequestSignal)
	benign2xx := 0
	for _, s := range signals {
		k := signalScope{site: s.SiteRouteID, host: s.Host}
		byScope[k] = append(byScope[k], s)
		if !s.AttackRule && s.StatusCode >= 200 && s.StatusCode <= 299 {
			benign2xx++
		}
	}
	for _, sigs := range byScope {
		slices.SortFunc(sigs, func(a, b logstore.RequestSignal) int {
			return cmp.Or(cmp.Compare(a.StartedAtUnixUs, b.StartedAtUnixUs), cmp.Compare(a.RequestID, b.RequestID))
		})
	}

	var attackBursts, probeEvidences, clientBursts, rateBursts []behavior.Evidence
	for _, ev := range evidences {
		switch ev.Scenario {
		case behavior.AttackRuleBurst:
			attackBursts = append(attackBursts, ev)
		case behavior.HTTPProbe, behavior.UnroutedProbing:
			probeEvidences = append(probeEvidences, ev)
		case behavior.ClientErrorBurst:
			clientBursts = append(clientBursts, ev)
		case behavior.RateLimitBurst:
			rateBursts = append(rateBursts, ev)
		}
	}

	covered := make(map[signalScope][]timeSpan)

	// 1. Confirmed WAF attack protection decisions (T1190).
	attackSpans := clusterEvidences(attackBursts, gapUs)
	var attackEpisodes []scoredEpisode
	attackEvents := 0
	for scope, sigs := range byScope {
		var curStart, curEnd int64
		curCount := 0
		flushAttack := func() {
			if curCount == 0 {
				return
			}
			burst := 0.0
			if overlapsAny(attackSpans[scope], curStart, curEnd) {
				burst = 8.0
			}
			attackEpisodes = append(attackEpisodes, scoredEpisode{
				lastUs: curEnd,
				score:  32.0 + 10.0*math.Log(float64(curCount)) + burst,
			})
			attackEvents += curCount
			covered[scope] = append(covered[scope], timeSpan{startUs: curStart, endUs: curEnd + gapUs})
		}
		for _, s := range sigs {
			if !s.AttackRule {
				continue
			}
			if curCount > 0 && s.StartedAtUnixUs-curEnd < gapUs {
				curEnd = max(curEnd, s.StartedAtUnixUs)
				curCount++
			} else {
				flushAttack()
				curStart, curEnd, curCount = s.StartedAtUnixUs, s.StartedAtUnixUs, 1
			}
		}
		flushAttack()
	}

	// 2. Multi-path reconnaissance & unrouted probing (T1595).
	const minReconEvents = 8
	var reconEpisodes []scoredEpisode
	reconEvents := 0
	reconTargets := make(map[string]struct{})
	for scope, eps := range clusterEvidences(probeEvidences, gapUs) {
		sigs := byScope[scope]
		for _, ep := range eps {
			epPaths := make(map[string]struct{})
			events := 0
			var lastSigUs int64
			for _, s := range sliceTimeWindow(sigs, ep.startUs, ep.endUs+gapUs) {
				if s.AttackRule || s.Path == "" || behavior.StaticResource(s.Path) {
					continue
				}
				var pathKey string
				switch {
				case s.StatusCode == 400 || s.StatusCode == 403 || s.StatusCode == 404:
					pathKey = s.Path
				case s.StatusCode == 421 && s.SiteRouteID == 0:
					pathKey = strings.ToLower(s.Path)
				default:
					continue
				}
				events++
				epPaths[pathKey] = struct{}{}
				if s.StartedAtUnixUs > lastSigUs {
					lastSigUs = s.StartedAtUnixUs
				}
			}
			if events < minReconEvents || len(epPaths) == 0 {
				continue
			}
			for p := range epPaths {
				reconTargets[p] = struct{}{}
			}
			reconEvents += events
			reconEpisodes = append(reconEpisodes, scoredEpisode{
				lastUs: max(ep.endUs, lastSigUs),
				score:  max(20.0, 12.0*math.Log(float64(events))+4.0*math.Log(float64(len(epPaths)))-6.0),
			})
			covered[scope] = append(covered[scope], timeSpan{startUs: ep.startUs, endUs: ep.endUs + gapUs})
		}
	}

	// 3. Concentrated client-error & brute-force bursts (T1110), excluding
	// windows already scored by attack_block or recon_probing.
	const minClientBurstEvents = 10
	var filteredClientBursts []behavior.Evidence
	for _, ev := range clientBursts {
		k := signalScope{site: ev.SiteRouteID, host: ev.Host}
		if overlapsAny(covered[k], ev.StartedAt.UnixMicro(), ev.EndedAt.UnixMicro()) {
			continue
		}
		filteredClientBursts = append(filteredClientBursts, ev)
	}
	var clientEpisodes []scoredEpisode
	clientEvents := 0
	for scope, eps := range clusterEvidences(filteredClientBursts, gapUs) {
		sigs := byScope[scope]
		for _, ep := range eps {
			events := 0
			var lastSigUs int64
			for _, s := range sliceTimeWindow(sigs, ep.startUs, ep.endUs+gapUs) {
				if s.AttackRule || s.Path == "" || behavior.StaticResource(s.Path) {
					continue
				}
				switch s.StatusCode {
				case 400, 401, 403, 404, 421:
					events++
					if s.StartedAtUnixUs > lastSigUs {
						lastSigUs = s.StartedAtUnixUs
					}
				}
			}
			if events < minClientBurstEvents {
				continue
			}
			clientEvents += events
			clientEpisodes = append(clientEpisodes, scoredEpisode{
				lastUs: max(ep.endUs, lastSigUs),
				score:  min(65.0, max(20.0, 11.0*math.Log(float64(events))-4.0)),
			})
		}
	}

	// 4. Published site rate-limit abuse bursts (T1499).
	var rateEpisodes []scoredEpisode
	rateEvents := 0
	for scope, eps := range clusterEvidences(rateBursts, gapUs) {
		sigs := byScope[scope]
		for _, ep := range eps {
			events := 0
			var lastSigUs int64
			for _, s := range sliceTimeWindow(sigs, ep.startUs, ep.endUs+gapUs) {
				if s.SiteRouteID != 0 && s.StatusCode == http.StatusTooManyRequests {
					events++
					if s.StartedAtUnixUs > lastSigUs {
						lastSigUs = s.StartedAtUnixUs
					}
				}
			}
			if events == 0 {
				continue
			}
			rateEvents += events
			rateEpisodes = append(rateEpisodes, scoredEpisode{
				lastUs: max(ep.endUs, lastSigUs),
				score:  max(18.0, 9.0*math.Log(float64(events))+2.0),
			})
		}
	}

	type catEntry struct {
		score float64
		sig   *RiskSignal
	}
	candidates := []catEntry{}
	for _, item := range []struct {
		spec     categorySpec
		episodes []scoredEpisode
		events   int
		targets  int
	}{
		{specAttackBlock, attackEpisodes, attackEvents, 0},
		{specReconProbing, reconEpisodes, reconEvents, len(reconTargets)},
		{specClientAbuse, clientEpisodes, clientEvents, 0},
		{specRateAbuse, rateEpisodes, rateEvents, 0},
	} {
		score, sig := aggregateCategory(item.spec, item.episodes, item.events, item.targets, cutoffUs)
		if sig != nil {
			candidates = append(candidates, catEntry{score: score, sig: sig})
		}
	}

	if len(candidates) == 0 {
		return ipEvaluation{signalsJSON: "[]"}
	}

	slices.SortFunc(candidates, func(a, b catEntry) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.sig.Category, b.sig.Category))
	})

	weights := []float64{1.0, 0.55, 0.35, 0.25}
	total := 0.0
	meaningful := 0
	totalEpisodes := 0
	var lastHitUs int64
	riskSignals := make([]RiskSignal, 0, len(candidates))
	for i, c := range candidates {
		total += weights[i] * c.score
		if c.score >= 15.0 {
			meaningful++
		}
		totalEpisodes += c.sig.Episodes
		if c.sig.LastSeen != nil {
			lastHitUs = max(lastHitUs, c.sig.LastSeen.UnixMicro())
		}
		riskSignals = append(riskSignals, *c.sig)
	}
	if meaningful >= 3 {
		total += 12.0
	} else if meaningful == 2 {
		total += 6.0
	}

	finalScore := min(100, max(0, int(math.Round(total))))
	eligible := len(signals)
	mixed := finalScore > 0 && benign2xx >= 20 && (benign2xx >= 100 || benign2xx*4 >= eligible)

	rawJSON, err := json.Marshal(riskSignals)
	if err != nil {
		rawJSON = []byte("[]")
	}
	return ipEvaluation{
		score:        finalScore,
		episodes:     totalEpisodes,
		lastHitUs:    lastHitUs,
		mixedTraffic: mixed,
		signals:      riskSignals,
		signalsJSON:  string(rawJSON),
	}
}
