// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netquality

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality"
	pkggeoip "github.com/Rain-kl/OpenFlare/pkg/geoip"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

func (p *Predictor) predictInferredUpstream(q PredictQuery, targetGeoBase float64, geoKnown bool) (PredictionResult, bool) {
	rows := p.rowsByNode[q.NodeID]
	if len(rows) == 0 || !geoKnown || targetGeoBase < 0 {
		return PredictionResult{}, false
	}

	targetProf := p.getASProfile(q.ClientASN)
	candidates := make([]weightedCandidate, 0, len(rows))
	var totalWeight float64
	var latestObs time.Time
	var totalSamples uint64

	for _, row := range rows {
		cand, obs, ok := p.scoreCandidateRow(q, targetProf, row)
		if !ok {
			continue
		}
		if len(candidates) == 0 || obs.After(latestObs) {
			latestObs = obs
		}
		candidates = append(candidates, cand)
		totalWeight += cand.weight
		totalSamples += uint64(max(1, row.TCPSampleCount+row.ProbeSampleCount+row.TraceSampleCount)) //nolint:gosec // >= 1
	}

	if len(candidates) == 0 || totalWeight < inferredMinTotalWeight {
		return PredictionResult{}, false
	}

	medExtra, iqrExtra := weightedMedianAndIQR(candidates, totalWeight)
	inferredRTT := targetGeoBase + medExtra
	priorRTT := targetGeoBase*geoPriorDetourFactor + geoPriorAddBaseMs
	alpha := totalWeight / (totalWeight + inferredShrinkageLambda)
	finalRTT := math.Max(minPredictedRTTMs, alpha*inferredRTT+(1.0-alpha)*priorRTT)

	conf := inferredBaseConfidence + inferredConfWeightSpan*alpha*(1.0/(1.0+iqrExtra/inferredDispersionScaleMs))
	conf = math.Max(inferredMinConfidence, math.Min(inferredMaxConfidence, conf))

	return PredictionResult{
		RTTMs:                 round2(finalRTT),
		RTTP95Ms:              round2(finalRTT + inferredP95SpreadWeight*iqrExtra),
		CandidateDispersionMs: round2(iqrExtra),
		Confidence:            round4(conf),
		MeasurementSource:     networkquality.MeasurementSourceNone,
		PredictionMethod:      PredictionMethodInferredUpstream,
		GeoBaseRTTMs:          round2(targetGeoBase),
		GeoBaseKnown:          true,
		SampleCount:           totalSamples,
		LastObservedAt:        new(latestObs),
		AnycastIsolated:       q.AnycastStatus == pkgnetintel.AnycastStatusConfirmed,
	}, true
}

func (p *Predictor) scoreCandidateRow(
	q PredictQuery,
	targetProf pkgnetintel.ASUpstreamProfile,
	row *networkquality.OpenFlareNetworkQualityMatrix,
) (weightedCandidate, time.Time, bool) {
	if row == nil || row.EffectiveRTTMs <= 0 || !hasKnownRowGeoBase(row) {
		return weightedCandidate{}, time.Time{}, false
	}
	if row.AggregationLevel == networkquality.QualityAggregationLevelRegion && q.ClientCountry != row.ClientCountry {
		return weightedCandidate{}, time.Time{}, false
	}
	obs := row.LastObservedAt
	var obsTime time.Time
	if obs != nil {
		obsTime = *obs
	} else {
		obsTime = row.UpdatedAt
	}
	age := max(time.Duration(0), p.currentTime().Sub(obsTime))
	if age > inferredMaxCandidateAge {
		return weightedCandidate{}, time.Time{}, false
	}

	extra := row.EffectiveRTTMs - row.GeoBaseRTTMs
	wGeo := computeCandidateGeoWeight(q, row, extra < 0)
	wNet := p.computeCandidateNetWeight(q.ClientASN, targetProf, row)
	wFam := 1.0
	if q.IPFamily != pkgnetintel.IPFamilyUnknown && row.IPFamily != pkgnetintel.IPFamilyUnknown && q.IPFamily != row.IPFamily {
		wFam = crossFamilyWeight
	}
	wFresh := math.Exp(-math.Ln2 * age.Hours() / candidateFreshHalfLifeH)
	wQual := math.Max(candidateMinQualityW, math.Min(1.0, row.Confidence))

	w := wGeo * wNet * wFam * wFresh * wQual
	if w <= 0 {
		return weightedCandidate{}, time.Time{}, false
	}
	return weightedCandidate{
		extra:  extra,
		weight: w,
	}, obsTime, true
}

func computeCandidateGeoWeight(q PredictQuery, row *networkquality.OpenFlareNetworkQualityMatrix, negativeResidual bool) float64 {
	var w float64
	switch {
	case q.ClientRegion != "" && strings.EqualFold(q.ClientRegion, row.ClientRegion):
		w = geoWeightSameRegion
	case q.ClientCountry != "" && strings.EqualFold(q.ClientCountry, row.ClientCountry):
		w = geoWeightSameCountry
	case q.ClientCountry != "" && row.ClientCountry != "" && hasKnownRowGeoBase(row):
		w = geoWeightRegional
	default:
		w = geoWeightCrossRegion
	}
	if negativeResidual {
		w *= negativeResidualGeoFactor
	}
	return w
}

func (p *Predictor) computeCandidateNetWeight(targetASN uint32, targetProf pkgnetintel.ASUpstreamProfile, row *networkquality.OpenFlareNetworkQualityMatrix) float64 {
	if targetASN == 0 || row.ClientASN == 0 {
		return unknownNetSimWeight
	}
	if targetASN == row.ClientASN {
		return 1.0
	}
	candProf := p.getASProfile(row.ClientASN)
	sim := pkgnetintel.ComputeNetworkSimilarity(targetProf, candProf, 0)
	if !sim.Known {
		return unknownNetSimWeight
	}
	return netSimBaseWeight + netSimSpanWeight*sim.Score
}

func (p *Predictor) predictFromSimilarNode(q PredictQuery, targetGeoBase float64, geoKnown bool) (PredictionResult, bool) {
	curProf, ok := p.nodeProfiles[q.NodeID]
	if !ok || curProf.OwnerUserID == 0 || curProf.GeoLatitude == nil || curProf.GeoLongitude == nil {
		return PredictionResult{}, false
	}

	type siblingCand struct {
		nodeID string
		weight float64
	}
	var siblings []siblingCand
	for id, prof := range p.nodeProfiles {
		if id == q.NodeID || len(p.rowsByNode[id]) == 0 {
			continue
		}
		if weight, match := similarNodeWeight(curProf, prof); match {
			siblings = append(siblings, siblingCand{nodeID: id, weight: weight})
		}
	}
	if len(siblings) == 0 {
		return PredictionResult{}, false
	}
	sort.Slice(siblings, func(i, j int) bool {
		if siblings[i].weight != siblings[j].weight {
			return siblings[i].weight > siblings[j].weight
		}
		return siblings[i].nodeID < siblings[j].nodeID
	})

	subQ := q
	subQ.NodeID = siblings[0].nodeID
	res := p.predictUncached(subQ, false)
	if res.PredictionMethod == PredictionMethodGeoPrior {
		return PredictionResult{}, false
	}
	res.PredictionMethod = PredictionMethodSimilarNode
	res.MeasurementSource = networkquality.MeasurementSourceNone
	res.Confidence = round4(math.Max(minSampleConfidence, res.Confidence*siblingConfMultiplier*siblings[0].weight))
	if geoKnown {
		res.GeoBaseRTTMs = round2(targetGeoBase)
		res.GeoBaseKnown = true
	}
	return res, true
}

func similarNodeWeight(curProf, prof NodeNetworkProfile) (float64, bool) {
	if prof.OwnerUserID != curProf.OwnerUserID || prof.GeoLatitude == nil || prof.GeoLongitude == nil {
		return 0, false
	}
	if pkgnetintel.DistanceKm(*curProf.GeoLatitude, *curProf.GeoLongitude, *prof.GeoLatitude, *prof.GeoLongitude) > siblingMaxDistanceKm {
		return 0, false
	}
	if curProf.ASN > 0 && curProf.ASN == prof.ASN {
		return siblingSameASNW, true
	}
	if curProf.ASN == 0 && prof.ASN == 0 && curProf.Country != "" && curProf.Country == prof.Country {
		return siblingSameASNW, true
	}
	return 0, false
}

func buildGeoPriorPrediction(targetGeoBase, geoConf float64, geoKnown, anycastIsolated bool) PredictionResult {
	if !geoKnown || targetGeoBase < 0 {
		return PredictionResult{
			RTTMs:             unknownGeoPriorMs,
			RTTP95Ms:          unknownGeoPriorMs,
			Confidence:        geoPriorUnknownConf,
			MeasurementSource: networkquality.MeasurementSourceNone,
			PredictionMethod:  PredictionMethodGeoPrior,
			GeoBaseRTTMs:      0,
			GeoBaseKnown:      false,
			AnycastIsolated:   anycastIsolated,
		}
	}
	rtt := math.Max(minPredictedRTTMs, targetGeoBase*geoPriorDetourFactor+geoPriorAddBaseMs)
	conf := math.Max(geoPriorUnknownConf, math.Min(geoPriorMaxConfidence, geoPriorConfScale*max(geoPriorMinConfFloor, geoConf)))
	return PredictionResult{
		RTTMs:             round2(rtt),
		RTTP95Ms:          round2(rtt * geoPriorP95Multiplier),
		Confidence:        round4(conf),
		MeasurementSource: networkquality.MeasurementSourceNone,
		PredictionMethod:  PredictionMethodGeoPrior,
		GeoBaseRTTMs:      round2(targetGeoBase),
		GeoBaseKnown:      true,
		AnycastIsolated:   anycastIsolated,
	}
}

func (p *Predictor) computeTargetGeoBase(q PredictQuery) (baseRTT, geoConf float64, geoKnown bool) {
	node, ok := p.nodes[q.NodeID]
	if !ok || node.GeoLatitude == nil || node.GeoLongitude == nil || !isValidCoord(*node.GeoLatitude, *node.GeoLongitude) {
		return 0, 0, false
	}
	cLat, cLon, cSource, cAccKm := resolveTargetGeoCoords(q)
	if cLat == nil || cLon == nil || !isValidCoord(*cLat, *cLon) {
		return 0, 0, false
	}
	distKm := pkgnetintel.DistanceKm(*node.GeoLatitude, *node.GeoLongitude, *cLat, *cLon)
	baseRTT = pkgnetintel.GeoBaseRTTMs(distKm)
	nodeConf := pkgnetintel.GeoLocationConfidence(resolveNodeGeoSource(node), defaultCityAccuracyKm)
	clientConf := pkgnetintel.GeoLocationConfidence(cSource, cAccKm)
	return baseRTT, math.Min(nodeConf, clientConf), true
}

func resolveTargetGeoCoords(q PredictQuery) (lat, lon *float64, geoSource string, accKm float64) {
	if q.ClientLat != nil && q.ClientLon != nil && isValidCoord(*q.ClientLat, *q.ClientLon) {
		return q.ClientLat, q.ClientLon, q.GeoSource, q.GeoAccuracyKm
	}
	if q.ClientCountry != "" {
		if cLat, cLon, ok := pkggeoip.CountryCentroidByISO(q.ClientCountry); ok {
			return &cLat, &cLon, pkgnetintel.GeoSourceCountry, minGeoSourceWeightFallback
		}
	}
	return nil, nil, pkgnetintel.GeoSourceUnknown, 0
}

func (p *Predictor) getASProfile(asn uint32) pkgnetintel.ASUpstreamProfile {
	if asn == 0 {
		return pkgnetintel.ASUpstreamProfile{}
	}
	p.asProfilesMu.RLock()
	prof, ok := p.asProfiles[asn]
	p.asProfilesMu.RUnlock()
	if ok {
		return prof
	}
	computed := netintel.ExtractASUpstreamProfile(asn)
	p.asProfilesMu.Lock()
	if existing, exists := p.asProfiles[asn]; exists {
		p.asProfilesMu.Unlock()
		return existing
	}
	if p.asProfiles == nil {
		p.asProfiles = make(map[uint32]pkgnetintel.ASUpstreamProfile)
	}
	p.asProfiles[asn] = computed
	p.asProfilesMu.Unlock()
	return computed
}

func (p *Predictor) attachError(res PredictionResult) PredictionResult {
	if p.calibration != nil {
		res.ErrorMs = p.calibration.Lookup(res.PredictionMethod, res.Confidence)
	}
	return res
}

// weightedMedianAndIQR sorts the private candidates for one prediction, never the shared matrix rows.
func weightedMedianAndIQR(cands []weightedCandidate, totalW float64) (median, iqr float64) {
	if len(cands) == 0 || totalW <= 0 {
		return 0, 0
	}
	sort.Slice(cands, func(i, j int) bool {
		return cands[i].extra < cands[j].extra
	})
	q25 := weightedQuantile(cands, totalW, quartileLower)
	q50 := weightedQuantile(cands, totalW, quartileMedian)
	q75 := weightedQuantile(cands, totalW, quartileUpper)
	return q50, math.Max(0, q75-q25)
}

func weightedQuantile(sorted []weightedCandidate, totalW, q float64) float64 {
	target := q * totalW
	var cum float64
	for _, c := range sorted {
		cum += c.weight
		if cum >= target {
			return c.extra
		}
	}
	return sorted[len(sorted)-1].extra
}

func normalizePredictorIPFamily(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case pkgnetintel.IPFamilyIPv4:
		return pkgnetintel.IPFamilyIPv4
	case pkgnetintel.IPFamilyIPv6:
		return pkgnetintel.IPFamilyIPv6
	default:
		return pkgnetintel.IPFamilyUnknown
	}
}

func normalizePredictorAggLevel(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), networkquality.QualityAggregationLevelRegion) {
		return networkquality.QualityAggregationLevelRegion
	}
	return networkquality.QualityAggregationLevelCountry
}

// ComputeQualityScore computes a [1, 100] node ranking score from a PredictionResult (keeping RTTMs unpenalized).
func ComputeQualityScore(res PredictionResult) float64 {
	rtt := res.RTTMs
	if rtt <= 0 {
		rtt = unknownGeoPriorMs
	}
	if res.CandidateDispersionMs > 0 {
		rtt += qualityDispersionShare * res.CandidateDispersionMs
	}
	return round2(math.Max(minQualityScore, maxQualityScore/(1.0+rtt/qualityScoreRTTScale)))
}
