// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package nettools

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netquality"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
)

type resolvedTargetQuery struct {
	targetIP      string
	targetASN     uint32
	targetCountry string
	targetRegion  string
	ipFamily      string
	clientLat     *float64
	clientLon     *float64
	geoAccuracyKm float64
	geoSource     string
	anycastStatus string
}

func enrichResolvedTargetFromIP(out *resolvedTargetQuery) {
	if out.targetIP == "" {
		return
	}
	if out.ipFamily == "" {
		out.ipFamily = pkgnetintel.DetectIPFamily(out.targetIP)
	}
	res := netintel.LookupIP(out.targetIP)
	if res == nil {
		return
	}
	if out.targetASN == 0 {
		out.targetASN = res.ASN
	}
	if out.targetCountry == "" {
		out.targetCountry = res.CountryISO
	}
	if out.targetRegion == "" {
		out.targetRegion = res.RegionCode
	}
	out.clientLat = res.Latitude
	out.clientLon = res.Longitude
	out.geoAccuracyKm = res.AccuracyRadiusKm
	out.geoSource = res.GeoSource
	out.anycastStatus = res.AnycastStatus
}

func resolveTargetQueryContext(
	targetIP string,
	targetASN uint32,
	targetCountry string,
	targetRegion string,
	ipFamily string,
) resolvedTargetQuery {
	out := resolvedTargetQuery{
		targetIP:      strings.TrimSpace(targetIP),
		targetASN:     targetASN,
		targetCountry: strings.ToUpper(strings.TrimSpace(targetCountry)),
		targetRegion:  strings.ToUpper(strings.TrimSpace(targetRegion)),
		ipFamily:      strings.ToLower(strings.TrimSpace(ipFamily)),
	}
	enrichResolvedTargetFromIP(&out)
	if out.targetCountry == "" && out.targetASN > 0 {
		if info := netintel.LookupASN(out.targetASN); info != nil && info.Country != "" {
			out.targetCountry = strings.ToUpper(strings.TrimSpace(info.Country))
		}
	}
	if out.targetCountry != "" && out.targetRegion != "" {
		out.targetRegion = pkgnetintel.NormalizeMatrixRegion(out.targetCountry, out.targetRegion)
	}
	if out.ipFamily != pkgnetintel.IPFamilyIPv4 && out.ipFamily != pkgnetintel.IPFamilyIPv6 {
		out.ipFamily = pkgnetintel.IPFamilyUnknown
	}
	return out
}

func predictionDataSource(method string) string {
	if method == netquality.PredictionMethodExactRegion || method == netquality.PredictionMethodCountryRollup {
		return model.QualityMatrixDataSourceMeasured
	}
	return model.QualityMatrixDataSourcePredicted
}

func buildPredictQueryForNode(nodeID string, target resolvedTargetQuery) netquality.PredictQuery {
	return netquality.PredictQuery{
		NodeID:        nodeID,
		ClientASN:     target.targetASN,
		ClientCountry: target.targetCountry,
		ClientRegion:  target.targetRegion,
		IPFamily:      target.ipFamily,
		ClientLat:     target.clientLat,
		ClientLon:     target.clientLon,
		GeoAccuracyKm: target.geoAccuracyKm,
		GeoSource:     target.geoSource,
		AnycastStatus: target.anycastStatus,
	}
}

func buildNodeQualityPrediction(n model.OpenFlareNode, res netquality.PredictionResult) NodeQualityPrediction {
	return NodeQualityPrediction{
		NodeID:                n.NodeID,
		NodeName:              n.Name,
		NodeIP:                n.IP,
		NodeGeo:               n.GeoName,
		NodeASN:               n.ASN,
		NodeASNName:           n.ASNOrg,
		NetworkGroup:          n.NetworkGroup,
		GeoSource:             n.GeoSource,
		EffectiveRTTMs:        res.RTTMs,
		RTTP95Ms:              res.RTTP95Ms,
		CandidateDispersionMs: res.CandidateDispersionMs,
		PredictionErrorMs:     res.ErrorMs,
		QualityScore:          netquality.ComputeQualityScore(res),
		Confidence:            res.Confidence,
		MeasurementSource:     res.MeasurementSource,
		PredictionMethod:      res.PredictionMethod,
		GeoBaseRTTMs:          res.GeoBaseRTTMs,
		GeoBaseKnown:          res.GeoBaseKnown,
		SampleCount:           res.SampleCount,
		DistinctPrefixes:      res.DistinctPrefixes,
		LastObservedAt:        res.LastObservedAt,
		AnycastIsolated:       res.AnycastIsolated,
		DataSource:            predictionDataSource(res.PredictionMethod),
	}
}

func buildASPathComparisonItem(
	n model.OpenFlareNode,
	target resolvedTargetQuery,
	predictor *netquality.Predictor,
	matrixByNode map[string]*model.OpenFlareNetworkQualityMatrix,
	observedAdj map[uint32][]uint32,
) NodeASPathComparison {
	if n.ASN == 0 && strings.TrimSpace(n.IP) != "" {
		netintel.EnrichNodeASN(&n)
	}
	predRes := predictor.Predict(buildPredictQueryForNode(n.NodeID, target))
	item := NodeASPathComparison{
		NodeQualityPrediction: buildNodeQualityPrediction(n, predRes),
	}
	if m := matrixByNode[n.NodeID]; m != nil {
		var recordedPath []uint32
		if json.Unmarshal([]byte(m.TraceASPath), &recordedPath) == nil && len(recordedPath) > 0 {
			item.ASHops = max(0, len(recordedPath)-1)
			item.Path = enrichASPathHops(recordedPath)
		}
	}
	if len(item.Path) == 0 && n.ASN > 0 && target.targetASN > 0 {
		if hops, path, ok := netintel.EstimateASPath(n.ASN, target.targetASN, observedAdj); ok {
			item.ASHops = hops
			item.Path = enrichASPathHops(path)
		}
	}
	if item.Path == nil {
		item.Path = []ASPathHopNode{}
	}
	return item
}

func loadObservedAdjacencyMap(ctx context.Context) map[uint32][]uint32 {
	edges, _ := repository.ListOpenFlareASTopologyEdges(ctx, maxASPathObservedEdge)
	observedAdj := make(map[uint32][]uint32)
	for _, e := range edges {
		if e == nil || e.SrcASN == 0 || e.DstASN == 0 || e.SrcASN == e.DstASN {
			continue
		}
		observedAdj[e.SrcASN] = append(observedAdj[e.SrcASN], e.DstASN)
		observedAdj[e.DstASN] = append(observedAdj[e.DstASN], e.SrcASN)
	}
	return observedAdj
}

func indexPreferredMatrixTraceByNode(
	rows []*model.OpenFlareNetworkQualityMatrix,
	country, ipFamily string,
) map[string]*model.OpenFlareNetworkQualityMatrix {
	best := make(map[string]*model.OpenFlareNetworkQualityMatrix, len(rows))
	bestScore := make(map[string]int, len(rows))
	for _, m := range rows {
		if m == nil || strings.TrimSpace(m.TraceASPath) == "" || m.TraceASPath == "[]" {
			continue
		}
		score := 1
		if country != "" && strings.EqualFold(m.ClientCountry, country) {
			score += 2
		}
		if ipFamily != "" && strings.EqualFold(m.IPFamily, ipFamily) {
			score++
		}
		if prevScore, ok := bestScore[m.NodeID]; !ok || score > prevScore {
			best[m.NodeID] = m
			bestScore[m.NodeID] = score
		}
	}
	return best
}

// TraceASPath compares estimated AS paths and measured/predicted quality across edge nodes toward a target ASN or IP.
func TraceASPath(ctx context.Context, input ASPathInput) (*ASPathResponse, error) {
	resolved := resolveTargetQueryContext(input.TargetIP, input.TargetASN, input.TargetCountry, input.TargetRegion, input.IPFamily)
	if resolved.targetASN == 0 {
		return nil, newValidationError(errASPathTargetRequired)
	}

	nodes, err := selectComparisonNodes(ctx, input.NodeIDs)
	if err != nil {
		return nil, err
	}
	predictor, err := netquality.LoadLivePredictor(ctx)
	if err != nil {
		return nil, err
	}
	observedAdj := loadObservedAdjacencyMap(ctx)
	matrixRows, _ := repository.ListOpenFlareNetworkQualityMatrixByClientASN(ctx, resolved.targetASN)
	matrixByNode := indexPreferredMatrixTraceByNode(matrixRows, resolved.targetCountry, resolved.ipFamily)

	comparisons := make([]NodeASPathComparison, 0, len(nodes))
	for _, n := range nodes {
		comparisons = append(comparisons, buildASPathComparisonItem(n, resolved, predictor, matrixByNode, observedAdj))
	}

	sort.Slice(comparisons, func(i, j int) bool {
		if comparisons[i].QualityScore != comparisons[j].QualityScore {
			return comparisons[i].QualityScore > comparisons[j].QualityScore
		}
		return comparisons[i].ASHops < comparisons[j].ASHops
	})

	return &ASPathResponse{
		TargetASN:     resolved.targetASN,
		TargetASNInfo: netintel.LookupASN(resolved.targetASN),
		TargetCountry: resolved.targetCountry,
		TargetRegion:  resolved.targetRegion,
		IPFamily:      resolved.ipFamily,
		Nodes:         comparisons,
		Attribution:   attributionBGPTools,
	}, nil
}

// PredictQualityMatrix predicts client-to-node latency and SmartDNS ranking scores across edge nodes.
func PredictQualityMatrix(ctx context.Context, input QualityPredictInput) (*QualityPredictResponse, error) {
	resolved := resolveTargetQueryContext(input.TargetIP, input.TargetASN, input.TargetCountry, input.TargetRegion, input.IPFamily)
	if resolved.targetIP == "" && resolved.targetASN == 0 && resolved.targetCountry == "" {
		return nil, newValidationError(errPredictTargetRequired)
	}
	nodes, err := selectComparisonNodes(ctx, input.NodeIDs)
	if err != nil {
		return nil, err
	}
	predictor, err := netquality.LoadLivePredictor(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]NodeQualityPrediction, 0, len(nodes))
	for _, n := range nodes {
		if n.ASN == 0 && strings.TrimSpace(n.IP) != "" {
			netintel.EnrichNodeASN(&n)
		}
		res := predictor.Predict(buildPredictQueryForNode(n.NodeID, resolved))
		out = append(out, buildNodeQualityPrediction(n, res))
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].QualityScore != out[j].QualityScore {
			return out[i].QualityScore > out[j].QualityScore
		}
		if out[i].EffectiveRTTMs != out[j].EffectiveRTTMs {
			return out[i].EffectiveRTTMs < out[j].EffectiveRTTMs
		}
		return out[i].Confidence > out[j].Confidence
	})

	var targetInfo *pkgnetintel.ASNInfo
	if resolved.targetASN > 0 {
		targetInfo = netintel.LookupASN(resolved.targetASN)
	}
	return &QualityPredictResponse{
		TargetIP:      resolved.targetIP,
		TargetASN:     resolved.targetASN,
		TargetASNInfo: targetInfo,
		TargetCountry: resolved.targetCountry,
		TargetRegion:  resolved.targetRegion,
		IPFamily:      resolved.ipFamily,
		AnycastStatus: resolved.anycastStatus,
		GeoSource:     resolved.geoSource,
		Nodes:         out,
		Attribution:   attributionBGPTools,
	}, nil
}

// ListQualityMatrix returns paginated network quality matrix entries enriched with node identity and geo info.
func ListQualityMatrix(ctx context.Context, query model.NetworkQualityMatrixQuery) (*QualityMatrixPage, error) {
	rows, total, err := repository.ListOpenFlareNetworkQualityMatrix(ctx, query)
	if err != nil {
		return nil, err
	}
	nodes, _ := repository.ListOpenFlareNodes(ctx)
	nodeMap := make(map[string]model.OpenFlareNode, len(nodes))
	for i := range nodes {
		nodeMap[nodes[i].NodeID] = nodes[i]
	}

	items := make([]QualityMatrixItem, 0, len(rows))
	for _, r := range rows {
		if r == nil {
			continue
		}
		n := nodeMap[r.NodeID]
		items = append(items, QualityMatrixItem{
			OpenFlareNetworkQualityMatrix: r,
			NodeName:                      n.Name,
			NodeGeo:                       n.GeoName,
			NodeStatus:                    n.Status,
			NodeNetworkGroup:              n.NetworkGroup,
			NodeGeoSource:                 n.GeoSource,
		})
	}
	return &QualityMatrixPage{
		Total:   total,
		Results: items,
	}, nil
}

func selectComparisonNodes(ctx context.Context, requestedIDs []string) ([]model.OpenFlareNode, error) {
	cleanIDs := cleanNodeIDSlice(requestedIDs)
	if len(cleanIDs) > 0 {
		return repository.ListOpenFlareNodesByNodeIDs(ctx, cleanIDs)
	}
	all, err := repository.ListOpenFlareNodes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.OpenFlareNode, 0, len(all))
	for i := range all {
		if all[i].NodeType == "" || all[i].NodeType == edgeNodeType {
			out = append(out, all[i])
		}
	}
	return out, nil
}

func enrichASPathHops(path []uint32) []ASPathHopNode {
	out := make([]ASPathHopNode, 0, len(path))
	for _, asn := range path {
		node := ASPathHopNode{ASN: asn}
		if info := netintel.LookupASN(asn); info != nil {
			node.Name = info.Name
			node.Country = info.Country
			node.Tags = info.Tags
		}
		out = append(out, node)
	}
	return out
}
