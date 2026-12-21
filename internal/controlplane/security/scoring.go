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
const ThreatModelVersion = "threat-posture/v3"

// Canonical behavioral threat categories aligned with MITRE ATT&CK tactics.
const (
	CategoryAttackBlock  = "attack_block"
	CategoryReconProbing = "recon_probing"
	CategoryClientAbuse  = "client_abuse"
	CategoryRateAbuse    = "rate_abuse"

	repeatedPathThreshold   = 2
	meaningfulSignalScore   = 15
	multiCategoryTwoCount   = 2
	multiCategoryThreeCount = 3
	maxThreatScore          = 100
	reconMinScore           = 20
	reconScoreOffset        = 6
	clientAbuseMinScore     = 20
	clientAbuseMaxScore     = 65
	clientAbuseScoreOffset  = 4
	rateAbuseMinScore       = 18
	rateAbuseScoreOffset    = 2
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

// A snapshot preserves the unrounded strength at LastSeen. Only RiskSignal
// crosses the API boundary. Reading a snapshot never updates its timestamp.
type storedSignal struct {
	RiskSignal
	Strength float64 `json:"strength"`
	score    float64
}

type categorySpec struct {
	taxonomy      string
	halfLifeHours float64
	cap           float64
	recurrence    float64
}

var categories = map[string]categorySpec{
	CategoryAttackBlock:  {taxonomy: "T1190", halfLifeHours: 72, cap: 85, recurrence: 16},
	CategoryReconProbing: {taxonomy: "T1595", halfLifeHours: 72, cap: 78, recurrence: 14},
	CategoryClientAbuse:  {taxonomy: "T1110", halfLifeHours: 48, cap: 74, recurrence: 12},
	CategoryRateAbuse:    {taxonomy: "T1499", halfLifeHours: 36, cap: 60, recurrence: 12},
}

type signalScope struct {
	site                     uint64
	host, scenario, authPath string
}

type timeSpan struct {
	startUs int64
	endUs   int64
	burst   bool
}

// The distinct-path bucket drains between long runs of the same path.
// Require repetitions on three targets so two unrelated failures cannot
// turn a single retry loop into a scan. Replay already sorted each scope.
func markSustainedProbes(rows []logstore.RequestSignal, triggers map[string]int64, windowUs int64) {
	const minRequests, minRepeatedTargets = 32, 3
	if len(rows) < minRequests {
		return
	}
	counts := make(map[string]int)
	left, repeated := 0, 0
	for i, s := range rows {
		counts[s.Path]++
		if counts[s.Path] == repeatedPathThreshold {
			repeated++
		}
		for s.StartedAtUnixUs-rows[left].StartedAtUnixUs >= windowUs {
			path := rows[left].Path
			counts[path]--
			if counts[path] == 1 {
				repeated--
			}
			left++
		}
		if i-left+1 < minRequests || repeated < minRepeatedTargets {
			continue
		}
		first := rows[left].StartedAtUnixUs
		if start := triggers[s.RequestID]; start == 0 || first < start {
			triggers[s.RequestID] = first
		}
	}
}

// Later rolling windows can reach behind an earlier fast probe. Merge all
// overlapping spans before counting requests, including the cooldown tail.
func clusterActivity(rows []logstore.RequestSignal, triggers map[string]int64, gapUs int64) []timeSpan {
	var spans []timeSpan
	for _, s := range rows {
		start, burst := triggers[s.RequestID]
		if !burst {
			if !s.AttackRule {
				continue
			}
			start = s.StartedAtUnixUs
		}
		for len(spans) > 0 {
			prev := spans[len(spans)-1]
			if start-prev.endUs >= gapUs {
				break
			}
			start = min(start, prev.startUs)
			burst = burst || prev.burst
			spans = spans[:len(spans)-1]
		}
		spans = append(spans, timeSpan{startUs: start, endUs: s.StartedAtUnixUs, burst: burst})
	}
	return spans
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

func (spec categorySpec) decay(ageUs int64) float64 {
	return math.Exp2(-float64(max(0, ageUs)) / float64(time.Hour.Microseconds()) / spec.halfLifeHours)
}

func aggregateCategory(name string, episodes []scoredEpisode, events, targets int) storedSignal {
	spec := categories[name]
	var latest int64
	for _, ep := range episodes {
		latest = max(latest, ep.lastUs)
	}
	var sum, peak, peakWeight float64
	for _, ep := range episodes {
		weight := spec.decay(latest - ep.lastUs)
		value := min(spec.cap, ep.score) * weight
		sum += weight
		if value > peak || value == peak && weight > peakWeight {
			peak, peakWeight = value, weight
		}
	}
	at := time.UnixMicro(latest).UTC()
	return storedSignal{
		RiskSignal: RiskSignal{Category: name, Taxonomy: spec.taxonomy, Episodes: len(episodes), Events: events, Targets: targets, LastSeen: &at},
		Strength:   min(spec.cap, peak+spec.recurrence*math.Log1p(max(0, sum-peakWeight))),
	}
}

// Re-rank at the requested instant: categories have different half-lives,
// and the multi-category bonus can disappear before a new sweep.
func scoreAt(signals []storedSignal, asOfUs int64) int {
	for i := range signals {
		s := &signals[i]
		s.score = s.Strength * categories[s.Category].decay(asOfUs-s.LastSeen.UnixMicro())
		s.Points = int(math.Round(s.score))
	}
	slices.SortFunc(signals, func(a, b storedSignal) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.Category, b.Category))
	})
	weights := [...]float64{1, 0.55, 0.35, 0.25}
	var total float64
	meaningful := 0
	for i, s := range signals {
		total += weights[i] * s.score
		if s.score >= meaningfulSignalScore {
			meaningful++
		}
	}
	if meaningful >= multiCategoryThreeCount {
		total += 12
	} else if meaningful == multiCategoryTwoCount {
		total += 6
	}
	return min(maxThreatScore, max(0, int(math.Round(total))))
}

func groupSignalsByScope(signals []logstore.RequestSignal) (map[signalScope][]logstore.RequestSignal, int) {
	byScope := make(map[signalScope][]logstore.RequestSignal)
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
		if scenario == behavior.UnroutedProbing {
			s.Path = strings.ToLower(s.Path)
		}
		byScope[k] = append(byScope[k], s)
	}
	return byScope, benign2xx
}

func evaluateIP(signals []logstore.RequestSignal, triggers map[string]int64, cutoffUs int64) ipEvaluation {
	gapUs := model.IncidentGap.Microseconds()
	byScope, benign2xx := groupSignalsByScope(signals)

	var attackEpisodes, reconEpisodes, clientEpisodes, rateEpisodes []scoredEpisode
	var attackEvents, reconEvents, clientEvents, rateEvents int
	reconTargets := make(map[string]struct{})
	for scope, activity := range byScope {
		if scope.scenario == behavior.UnroutedProbing {
			markSustainedProbes(activity, triggers, gapUs)
		}
		for _, span := range clusterActivity(activity, triggers, gapUs) {
			rows := sliceTimeWindow(activity, span.startUs, span.endUs+gapUs)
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
					paths[s.Path] = struct{}{}
					reconTargets[s.Path] = struct{}{}
				}
				ep.score = max(reconMinScore, 12*logCount+4*math.Log(float64(len(paths)))-reconScoreOffset)
				reconEvents += n
				reconEpisodes = append(reconEpisodes, ep)
			case behavior.ClientErrorBurst:
				ep.score = min(clientAbuseMaxScore, max(clientAbuseMinScore, 11*logCount-clientAbuseScoreOffset))
				clientEvents += n
				clientEpisodes = append(clientEpisodes, ep)
			case behavior.RateLimitBurst:
				ep.score = max(rateAbuseMinScore, 9*logCount+rateAbuseScoreOffset)
				rateEvents += n
				rateEpisodes = append(rateEpisodes, ep)
			}
		}
	}

	var riskSignals []storedSignal
	var lastHitUs int64
	totalEpisodes := 0
	for _, item := range []struct {
		name            string
		episodes        []scoredEpisode
		events, targets int
	}{
		{CategoryAttackBlock, attackEpisodes, attackEvents, 0},
		{CategoryReconProbing, reconEpisodes, reconEvents, len(reconTargets)},
		{CategoryClientAbuse, clientEpisodes, clientEvents, 0},
		{CategoryRateAbuse, rateEpisodes, rateEvents, 0},
	} {
		if len(item.episodes) == 0 {
			continue
		}
		sig := aggregateCategory(item.name, item.episodes, item.events, item.targets)
		totalEpisodes += sig.Episodes
		lastHitUs = max(lastHitUs, sig.LastSeen.UnixMicro())
		riskSignals = append(riskSignals, sig)
	}
	if len(riskSignals) == 0 {
		return ipEvaluation{signalsJSON: "[]"}
	}
	finalScore := scoreAt(riskSignals, cutoffUs)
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
