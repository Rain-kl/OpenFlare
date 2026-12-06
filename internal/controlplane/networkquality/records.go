// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package networkquality

import "github.com/Rain-kl/OpenFlare/internal/controlplane/networkquality/internal/store"

const (
	// SourceTCPPassive identifies passive downstream TCP_INFO samples.
	SourceTCPPassive = store.SourceTCPPassive
	// SourceTCPActive identifies active TCPing batch probes.
	SourceTCPActive = store.SourceTCPActive
	// SourceICMPActive identifies active ICMP ping batch probes.
	SourceICMPActive = store.SourceICMPActive
	// SourceTraceroute identifies active traceroute samples.
	SourceTraceroute = store.SourceTraceroute
	// MeasurementSourceNone marks rows/results without a direct measurement source.
	MeasurementSourceNone = store.MeasurementSourceNone

	// QualityMatrixDataSourceMeasured marks matrix rows backed by direct measurements.
	QualityMatrixDataSourceMeasured = store.QualityMatrixDataSourceMeasured
	// QualityMatrixDataSourcePredicted marks matrix rows estimated via AS graph / geo distance.
	QualityMatrixDataSourcePredicted = store.QualityMatrixDataSourcePredicted

	// QualityAggregationLevelCountry identifies country-level rolled-up matrix rows.
	QualityAggregationLevelCountry = store.QualityAggregationLevelCountry
	// QualityAggregationLevelRegion identifies subdivision/region-level rolled-up matrix rows.
	QualityAggregationLevelRegion = store.QualityAggregationLevelRegion

	// StatsVersionLegacy identifies legacy summary-only quality samples/matrix rows.
	StatsVersionLegacy = store.StatsVersionLegacy
	// StatsVersionHist64 identifies 64-bin log histogram + prefix sketch samples/matrix rows.
	StatsVersionHist64 = store.StatsVersionHist64

	// TracerouteTriggerManual marks user-triggered traceroute runs.
	TracerouteTriggerManual = store.TracerouteTriggerManual
	// TracerouteTriggerAuto marks background scheduled traceroute runs.
	TracerouteTriggerAuto = store.TracerouteTriggerAuto

	// ProbeTargetTypeAnchor classifies global public DNS/network reachability anchor targets.
	ProbeTargetTypeAnchor = store.ProbeTargetTypeAnchor
	// ProbeTargetTypeCustomerISP classifies explicit ISP/region targets representative of customer networks.
	ProbeTargetTypeCustomerISP = store.ProbeTargetTypeCustomerISP
	// ProbeTargetTypeManual classifies operator-configured arbitrary public targets.
	ProbeTargetTypeManual = store.ProbeTargetTypeManual

	// ProbeProtoICMP probes targets using ICMP echo.
	ProbeProtoICMP = store.ProbeProtoICMP
	// ProbeProtoTCP probes targets using TCP SYN/connect handshake timing.
	ProbeProtoTCP = store.ProbeProtoTCP
	// ProbeProtoTraceroute probes targets with full hop-by-hop trippy traceroute.
	ProbeProtoTraceroute = store.ProbeProtoTraceroute

	// QualityStateHealthy indicates fresh measurements consistent with normal uncongested routing.
	QualityStateHealthy = store.QualityStateHealthy
	// QualityStateDegraded indicates acute or sustained latency/retransmission degradation.
	QualityStateDegraded = store.QualityStateDegraded
	// QualityStateRecovering indicates an impaired link showing initial normal observations awaiting confirmation.
	QualityStateRecovering = store.QualityStateRecovering
	// QualityStateStale indicates no recent fresh measurements are available for the node-client slice.
	QualityStateStale = store.QualityStateStale
)

// MatrixQuery filters paginated network quality matrix queries.
type MatrixQuery = store.MatrixQuery

// TracerouteRecordQuery filters paginated traceroute history queries.
type TracerouteRecordQuery = store.TracerouteRecordQuery

// ProbeTargetQuery filters paginated active probe targets.
type ProbeTargetQuery = store.ProbeTargetQuery

// OpenFlareNetworkQualityMatrix stores measured network quality matrix entries.
type OpenFlareNetworkQualityMatrix = store.OpenFlareNetworkQualityMatrix

// OpenFlareASTopologyEdge stores an observed AS-to-AS hop link discovered via traceroute.
type OpenFlareASTopologyEdge = store.OpenFlareASTopologyEdge

// OpenFlareTracerouteRecord stores manual or scheduled traceroute outcomes.
type OpenFlareTracerouteRecord = store.OpenFlareTracerouteRecord

// OpenFlareProbeTarget stores a managed, SSRF-validated active probe target.
type OpenFlareProbeTarget = store.OpenFlareProbeTarget // @name model.OpenFlareProbeTarget

// OpenFlareProbeTargetState tracks per-node probe dispatch cooldown and failure backoff for one target.
type OpenFlareProbeTargetState = store.OpenFlareProbeTargetState
