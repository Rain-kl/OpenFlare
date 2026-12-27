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
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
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
