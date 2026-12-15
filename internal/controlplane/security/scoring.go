// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/behavior"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// ThreatModelVersion identifies the unified temporal semantic threat posture model.
const ThreatModelVersion = "threat-posture/v2"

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
	site                     uint64
	host, scenario, authPath string
}

type timeSpan struct {
	startUs int64
	endUs   int64
	burst   bool
}

type scopedActivity struct {
	requests []logstore.RequestSignal
	spans    []timeSpan
}

// Assign evidence to its exact bucket without persisting authentication paths.
func (a *scopedActivity) add(s logstore.RequestSignal, triggerStartUs, gapUs int64) {
	a.requests = append(a.requests, s)
	burst := triggerStartUs != 0
	if !burst && !s.AttackRule {
		return
	}
	start := s.StartedAtUnixUs
	if burst {
		start = triggerStartUs
	}
	if n := len(a.spans); n > 0 && start-a.spans[n-1].endUs < gapUs {
		last := &a.spans[n-1]
		last.endUs = s.StartedAtUnixUs
		last.burst = last.burst || burst
		return
	}
	a.spans = append(a.spans, timeSpan{startUs: start, endUs: s.StartedAtUnixUs, burst: burst})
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
	signalsJSON  string
}

func sliceTimeWindow(sigs []logstore.RequestSignal, startUs, untilUs int64) []logstore.RequestSignal {
	first := sort.Search(len(sigs), func(i int) bool { return sigs[i].StartedAtUnixUs >= startUs })
	last := sort.Search(len(sigs), func(i int) bool { return sigs[i].StartedAtUnixUs >= untilUs })
	return sigs[first:last]
}

func aggregateCategory(spec categorySpec, episodes []scoredEpisode, events, targets int, cutoffUs int64) (float64, *RiskSignal) {
	if len(episodes) == 0 {
		return 0, nil
	}
	var sumDecay, peakDecayed, peakDecay, latestDecay float64
	var lastSeenUs int64
	for _, ep := range episodes {
		ageHours := max(0.0, float64(cutoffUs-ep.lastUs)/float64(time.Hour.Microseconds()))
		decay := math.Exp2(-ageHours / spec.halfLifeHours)
		decayed := min(spec.cap, ep.score) * decay
		sumDecay += decay
		if decayed > peakDecayed {
			peakDecayed = decayed
			peakDecay = decay
		}
		if ep.lastUs > lastSeenUs {
			lastSeenUs = ep.lastUs
			latestDecay = decay
		}
	}
	// Scale the recurrence bonus and ceiling with the latest evidence.
	// Advancing the cutoff by one half-life halves even a saturated category.
	repeats := max(0.0, sumDecay-peakDecay) / latestDecay
	catScore := min(spec.cap*latestDecay, peakDecayed+spec.recurrence*latestDecay*math.Log1p(repeats))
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

func evaluateIP(signals []logstore.RequestSignal, triggers map[string]int64, cutoffUs int64) ipEvaluation {
	gapUs := model.IncidentGap.Microseconds()
	byScope := make(map[signalScope]*scopedActivity)
	benign2xx := 0
	for _, s := range signals {
		if !s.AttackRule && !s.PolicyBlocked && s.StatusCode >= 200 && s.StatusCode <= 299 {
			benign2xx++
		}
		scenario := behavior.CandidateScenario(s)
		if scenario == "" {
			continue
		}
		k := signalScope{site: s.SiteRouteID, host: s.Host, scenario: scenario}
		if scenario == behavior.ClientErrorBurst {
			k.authPath = s.Path
		}
		if byScope[k] == nil {
			byScope[k] = new(scopedActivity)
		}
		byScope[k].add(s, triggers[s.RequestID], gapUs)
	}

	var attackEpisodes, reconEpisodes, clientEpisodes, rateEpisodes []scoredEpisode
	var attackEvents, reconEvents, clientEvents, rateEvents int
	reconTargets := make(map[string]struct{})
	for scope, activity := range byScope {
		for _, span := range activity.spans {
			// During the detector cooldown, retain only matching requests.
			rows := sliceTimeWindow(activity.requests, span.startUs, span.endUs+gapUs)
			n := len(rows)
			ep := scoredEpisode{lastUs: rows[n-1].StartedAtUnixUs}
			logCount := math.Log(float64(n))
			switch scope.scenario {
			case behavior.AttackRuleBurst:
				ep.score = 32 + 10*logCount
				if span.burst {
					ep.score += 8
				}
				attackEvents += n
				attackEpisodes = append(attackEpisodes, ep)
			case behavior.HTTPProbe, behavior.UnroutedProbing:
				paths := make(map[string]struct{})
				for _, s := range rows {
					path := s.Path
					if scope.scenario == behavior.UnroutedProbing {
						path = strings.ToLower(path)
					}
					paths[path] = struct{}{}
					reconTargets[path] = struct{}{}
				}
				ep.score = max(20, 12*logCount+4*math.Log(float64(len(paths)))-6)
				reconEvents += n
				reconEpisodes = append(reconEpisodes, ep)
			case behavior.ClientErrorBurst:
				ep.score = min(65, max(20, 11*logCount-4))
				clientEvents += n
				clientEpisodes = append(clientEpisodes, ep)
			case behavior.RateLimitBurst:
				ep.score = max(18, 9*logCount+2)
				rateEvents += n
				rateEpisodes = append(rateEpisodes, ep)
			}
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
		signalsJSON:  string(rawJSON),
	}
}
