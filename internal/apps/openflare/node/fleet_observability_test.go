// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	analyticsmodel "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseFleetRangeSpec(t *testing.T) {
	spec, err := parseFleetRangeSpec("")
	require.NoError(t, err)
	assert.Equal(t, fleetRange24h, spec.key)
	assert.Equal(t, int64(3600), spec.bucketSeconds)

	spec, err = parseFleetRangeSpec("1h")
	require.NoError(t, err)
	assert.Equal(t, 24, spec.bucketCount)
	assert.Equal(t, int64(150), spec.bucketSeconds)

	spec, err = parseFleetRangeSpec("30d")
	require.NoError(t, err)
	assert.Equal(t, 30, spec.bucketCount)
	assert.Equal(t, int64(86400), spec.bucketSeconds)

	_, err = parseFleetRangeSpec("invalid")
	require.Error(t, err)
	assert.True(t, IsValidationError(err))
}

func TestFleetNodeTrafficAlignsWithHeartbeatBuckets(t *testing.T) {
	spec := fleetRangeSpec{bucketCount: 4, bucketSeconds: 150}
	start := int64(1500)
	rows := []analyticsmodel.NodeAccessLogPerformanceBucket{
		{NodeID: "a", BucketEpoch: 1950, RequestCount: 300, Status4xxCount: 120},
		{NodeID: "b", BucketEpoch: 1500, RequestCount: 50},
		{NodeID: "a", BucketEpoch: 1500, RequestCount: 5, Status5xxCount: 4},
		{NodeID: "a", BucketEpoch: 1800, RequestCount: 1, Status5xxCount: 1},
	}
	_, access, traffic := indexFleetAccessBuckets(rows, map[string]struct{}{"a": {}, "b": {}}, start, spec)
	in := &fleetInputs{
		spec: spec, startBucketEpoch: start, accessByNode: access, trafficByNode: traffic,
		metricByNode: map[string]map[int64]analyticsmodel.NodeMetricPerformanceBucket{
			"a": {1500: {}, 1650: {}, 1950: {}},
		},
	}
	row := buildFleetNodeRow(cpnode.OpenFlareNode{NodeID: "a"}, make([]FleetTrendPoint, spec.bucketCount), in, &FleetObservabilitySummary{}, &fleetOnlineAccum{})
	assert.Equal(t, []string{"online", "online", "offline", "online"}, row.UptimeSegments)
	require.NotNil(t, row.UptimePercent)
	assert.Equal(t, 75.0, *row.UptimePercent)
	assert.Equal(t, []FleetNodeTraffic{
		{RequestCount: 5, Status5xxCount: 4}, {}, {RequestCount: 1, Status5xxCount: 1}, {RequestCount: 300},
	}, row.UptimeTraffic)
	assert.Equal(t, []float64{5.0 / 150, 0, 1.0 / 150, 2}, row.RPSSparkline)
}

func TestClassifyFleetNodeHealth(t *testing.T) {
	f64 := func(v float64) *float64 { return &v }

	state, issues := classifyFleetNodeHealth(nodeStatusOffline, edgeStatusUnknown, 0, 0, nil, nil, nil, 0, nil, nil, 0, nil, 0)
	assert.Equal(t, fleetHealthOffline, state)
	assert.Equal(t, []string{"offline"}, issues)

	state, issues = classifyFleetNodeHealth(nodeStatusQuarantined, edgeStatusHealthy, 0, 0, f64(10), f64(20), f64(30), 0, nil, nil, 0, nil, 0)
	assert.Equal(t, fleetHealthQuarantined, state)
	assert.Equal(t, []string{"quarantined"}, issues)

	state, issues = classifyFleetNodeHealth(nodeStatusOnline, edgeStatusHealthy, 0, 0, f64(40), f64(92.4), f64(30), 100, f64(99.9), f64(30), 100, f64(18), 80)
	assert.Equal(t, fleetHealthCritical, state)
	assert.Contains(t, issues, "memory_critical")

	state, issues = classifyFleetNodeHealth(nodeStatusOnline, edgeStatusHealthy, 0, 0, f64(78), f64(50), f64(30), 50, f64(99.3), f64(30), 50, f64(20), 40)
	assert.Equal(t, fleetHealthWarning, state)
	assert.Contains(t, issues, "cpu_warning")
	assert.Contains(t, issues, "error_rate_warning")

	// Normal edge and origin RTT stay healthy regardless of long-lived/LLM request durations.
	state, issues = classifyFleetNodeHealth(nodeStatusOnline, edgeStatusHealthy, 0, 0, f64(32), f64(41), f64(28), 100, f64(99.95), f64(62.6), 100, f64(18.4), 60)
	assert.Equal(t, fleetHealthHealthy, state)
	assert.Empty(t, issues)

	// High origin RTT with sufficient samples raises latency_high warning.
	state, issues = classifyFleetNodeHealth(nodeStatusOnline, edgeStatusHealthy, 0, 0, f64(32), f64(41), f64(28), 100, f64(99.95), f64(40), 100, f64(280), 25)
	assert.Equal(t, fleetHealthWarning, state)
	assert.Contains(t, issues, "latency_high")

	// Low-sample RTT spike does not flip node health to warning.
	state, issues = classifyFleetNodeHealth(nodeStatusOnline, edgeStatusHealthy, 0, 0, f64(32), f64(41), f64(28), 100, f64(99.95), f64(40), 100, f64(400), 5)
	assert.Equal(t, fleetHealthHealthy, state)
	assert.Empty(t, issues)
}

func TestIndexRecentHealthByNodeSumsAcrossBucketsAndFiltersScope(t *testing.T) {
	rows := []analyticsmodel.NodeAccessLogPerformanceBucket{
		{NodeID: "edge-a", BucketEpoch: 3600, RequestCount: 15, Status5xxCount: 1, TCPRTTUsSum: 150000, TCPRTTCount: 15},
		{NodeID: "edge-a", BucketEpoch: 7200, RequestCount: 10, Status5xxCount: 1, TCPRTTUsSum: 250000, TCPRTTCount: 10},
		{NodeID: "outside", BucketEpoch: 7200, RequestCount: 100, Status5xxCount: 50},
	}
	byNode := indexRecentHealthByNode(rows, map[string]struct{}{"edge-a": {}})
	require.Contains(t, byNode, "edge-a")
	assert.NotContains(t, byNode, "outside")
	assert.Equal(t, int64(25), byNode["edge-a"].req)
	assert.Equal(t, int64(2), byNode["edge-a"].s5xx)
	assert.InDelta(t, 400000.0, byNode["edge-a"].rttSum, 0.001)
	assert.Equal(t, int64(25), byNode["edge-a"].rttCount)
}

func TestGetFleetObservabilityHealthUsesLastHour(t *testing.T) {
	conn := setupNodePageDB(t, 0)
	logstore.ResetForTest()
	t.Cleanup(logstore.ResetForTest)
	fleetStreamCache.mu.Lock()
	fleetStreamCache.entries = nil
	fleetStreamCache.mu.Unlock()
	t.Cleanup(func() {
		fleetStreamCache.mu.Lock()
		fleetStreamCache.entries = nil
		fleetStreamCache.mu.Unlock()
	})

	now := time.Now().UTC()
	require.NoError(t, conn.Create(&[]fixtures.OpenFlareNode{
		{NodeID: "edge-recovered", Name: "recovered", NodeType: nodeTypeEdgeNode, EdgeStatus: edgeStatusHealthy, LastSeenAt: &now, CreatedAt: now.Add(-48 * time.Hour)},
		{NodeID: "edge-recent-5xx", Name: "recent-5xx", NodeType: nodeTypeEdgeNode, EdgeStatus: edgeStatusHealthy, LastSeenAt: &now, CreatedAt: now.Add(-48 * time.Hour)},
		{NodeID: "edge-recent-slo", Name: "recent-slo", NodeType: nodeTypeEdgeNode, EdgeStatus: edgeStatusHealthy, LastSeenAt: &now, CreatedAt: now.Add(-48 * time.Hour)},
		{NodeID: "edge-recent-low", Name: "recent-low", NodeType: nodeTypeEdgeNode, EdgeStatus: edgeStatusHealthy, LastSeenAt: &now, CreatedAt: now.Add(-48 * time.Hour)},
	}).Error)

	logs := make([]analyticsmodel.NodeAccessLog, 0, 500)
	var nextID uint64 = 1
	addLogs := func(nodeID string, at time.Time, count int, status int32, rttUs uint32) {
		for range count {
			logs = append(logs, analyticsmodel.NodeAccessLog{
				ID:         nextID,
				NodeID:     nodeID,
				LoggedAt:   at,
				StatusCode: status,
				TCPRTTUs:   rttUs,
			})
			nextID++
		}
	}

	// Recovered node: severe 5xx and high RTT 2h ago, completely healthy in the last 1h.
	addLogs("edge-recovered", now.Add(-2*time.Hour), 20, 502, 400000)
	addLogs("edge-recovered", now.Add(-2*time.Hour), 20, 200, 400000)
	addLogs("edge-recovered", now.Add(-20*time.Minute), 25, 200, 15000)

	// Recent 5xx node: clean high-volume traffic 6h ago dilutes 24h rate (>99%), but recent 1h has 5xx >= 1%.
	addLogs("edge-recent-5xx", now.Add(-6*time.Hour), 200, 200, 10000)
	addLogs("edge-recent-5xx", now.Add(-30*time.Minute), 19, 200, 10000)
	addLogs("edge-recent-5xx", now.Add(-30*time.Minute), 1, 502, 10000)

	// Recent SLO warning node: 1 5xx in 120 requests (~0.83%) in last 1h.
	addLogs("edge-recent-slo", now.Add(-45*time.Minute), 119, 200, 10000)
	addLogs("edge-recent-slo", now.Add(-45*time.Minute), 1, 500, 10000)

	// Low-sample recent 5xx node: < 20 requests in last 1h stays healthy.
	addLogs("edge-recent-low", now.Add(-15*time.Minute), 5, 502, 10000)

	require.NoError(t, conn.CreateInBatches(&logs, 200).Error)

	view, err := GetFleetObservability(context.Background(), FleetObservabilityQuery{Range: fleetRange24h})
	require.NoError(t, err)
	assert.Equal(t, 2, view.Summary.AnomalyNodes)
	assert.Equal(t, 1, view.Summary.CriticalNodes)
	assert.Equal(t, 1, view.Summary.WarningNodes)

	byID := make(map[string]FleetNodeRow, len(view.Nodes))
	for _, row := range view.Nodes {
		byID[row.NodeID] = row
	}

	recovered := byID["edge-recovered"]
	assert.Equal(t, fleetHealthHealthy, recovered.HealthState)
	assert.Empty(t, recovered.IssueTags)
	assert.Equal(t, int64(65), recovered.RequestCount)
	assert.Equal(t, int64(20), recovered.Status5xxCount)
	require.NotNil(t, recovered.SuccessRatePercent)
	assert.InDelta(t, 69.23, *recovered.SuccessRatePercent, 0.05)

	recentCrit := byID["edge-recent-5xx"]
	assert.Equal(t, fleetHealthCritical, recentCrit.HealthState)
	assert.Equal(t, []string{"error_rate_critical"}, recentCrit.IssueTags)
	require.NotNil(t, recentCrit.SuccessRatePercent)
	assert.Greater(t, *recentCrit.SuccessRatePercent, fleetSuccessRateSLOPct)

	recentWarn := byID["edge-recent-slo"]
	assert.Equal(t, fleetHealthWarning, recentWarn.HealthState)
	assert.Equal(t, []string{"error_rate_warning"}, recentWarn.IssueTags)

	recentLow := byID["edge-recent-low"]
	assert.Equal(t, fleetHealthHealthy, recentLow.HealthState)
	assert.Empty(t, recentLow.IssueTags)
}

func TestStreamObservabilityUpdatesSendsInitialAndPeriodicFrames(t *testing.T) {
	orig := fleetStreamInterval
	fleetStreamInterval = 15 * time.Millisecond
	t.Cleanup(func() { fleetStreamInterval = orig })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var events []string
	var payloads []any
	calls := 0
	send := func(name string, value any) bool {
		events = append(events, name)
		payloads = append(payloads, value)
		if len(events) >= 3 {
			cancel()
		}
		return true
	}

	streamObservabilityUpdates(ctx, "observability", "snap-0", send, func(context.Context) (any, error) {
		calls++
		return "snap-1", nil
	})

	assert.Equal(t, []string{"heartbeat", "observability", "observability"}, events)
	assert.Equal(t, []any{"", "snap-0", "snap-1"}, payloads)
	assert.GreaterOrEqual(t, calls, 1)
}

func TestStreamFleetObservabilityHandlerRejectsInvalidRange(t *testing.T) {
	r := testhelper.NewTestGinEngine()
	r.GET("/api/v1/d/nodes/observability/events", StreamFleetObservabilityHandler)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/d/nodes/observability/events?range=99y", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), errInvalidNodeObservabilityQuery)
}

func TestStreamNodeObservabilityHandlerRejectsInvalidID(t *testing.T) {
	r := testhelper.NewTestGinEngine()
	r.GET("/api/v1/d/nodes/:id/observability/events", StreamNodeObservabilityHandler)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/d/nodes/abc/observability/events", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}
