// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package dashboard

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/observability"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func clearOverviewCache() {
	overviewCache.mu.Lock()
	defer overviewCache.mu.Unlock()
	overviewCache.entries = nil
}

func setupDashboardTestDB(t *testing.T) func() {
	t.Helper()
	testdb.OpenMigratedSQLite(t)
	testhelper.SetupMigratedLogStoreHooks(t)
	require.NoError(t, settings.SaveOrUpdateSystemConfig(t.Context(), model.ConfigKeyLogDatabase, "sqlite"))
	require.NoError(t, settings.SaveOrUpdateSystemConfig(t.Context(), model.ConfigKeyLogDBMigration, ""))
	clearOverviewCache()
	return func() {
		clearOverviewCache()
		db.SetDB(nil)
	}
}

func TestOverviewKeepsIdleNodesAndSkipsMissingMemory(t *testing.T) {
	overview := &OverviewView{}
	var cpu, mem int
	for _, sample := range []*model.OpenFlareMetricSnapshot{
		nil,
		{CPUUsagePercent: 0, MemoryUsedBytes: 0, MemoryTotalBytes: 100},
		{CPUUsagePercent: 30, MemoryUsedBytes: 50, MemoryTotalBytes: 100},
		{CPUUsagePercent: 0, MemoryUsedBytes: 50, MemoryTotalBytes: 0},
	} {
		cpu, mem = applyNodeSnapshotMetrics(&NodeHealth{}, sample, overview, cpu, mem)
	}
	require.Equal(t, 3, cpu)
	require.Equal(t, 2, mem)
	assert.Equal(t, 10.0, overview.Capacity.AverageCPUUsagePercent/float64(cpu))
	assert.Equal(t, 25.0, overview.Capacity.AverageMemoryUsagePercent/float64(mem))
}

func TestGetOverviewStructure(t *testing.T) {
	cleanup := setupDashboardTestDB(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now().UTC()
	lastSeen := now.Add(-15 * time.Second) // within default 60s offline threshold

	require.NoError(t, db.DB(ctx).Create(&fixtures.OpenFlareNode{
		NodeID:         "node-dashboard-1",
		Name:           "Edge 1",
		IP:             "10.0.0.1",
		Status:         "online",
		EdgeStatus:     "healthy",
		CurrentVersion: "v1.0.0",
		LastSeenAt:     &lastSeen,
	}).Error)
	require.NoError(t, db.DB(ctx).Create(&fixtures.OpenFlareNode{
		NodeID:     "node-dashboard-2",
		Name:       "Edge 2",
		IP:         "10.0.0.2",
		Status:     "pending",
		EdgeStatus: "unknown",
	}).Error)

	// Seed older + newer snapshots per node; health must use latest-per-node, not a global raw limit.
	sink, err := logstore.Active(ctx)
	require.NoError(t, err)
	require.NoError(t, sink.Observability.InsertMetricSnapshot(ctx, &model.OpenFlareMetricSnapshot{
		NodeID:           "node-dashboard-1",
		CapturedAt:       now.Add(-2 * time.Hour),
		CPUUsagePercent:  10,
		MemoryUsedBytes:  1,
		MemoryTotalBytes: 10,
	}))
	require.NoError(t, sink.Observability.InsertMetricSnapshot(ctx, &model.OpenFlareMetricSnapshot{
		NodeID:            "node-dashboard-1",
		CapturedAt:        now.Add(-time.Minute),
		CPUUsagePercent:   55,
		MemoryUsedBytes:   5,
		MemoryTotalBytes:  10,
		StorageUsedBytes:  2,
		StorageTotalBytes: 10,
	}))
	// Business traffic from access logs (L1 authority): 12 requests, 1 server error, 4 unique IPs.
	const testUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	logs := make([]*model.OpenFlareAccessLog, 0, 12)
	for i := 0; i < 11; i++ {
		logs = append(logs, &model.OpenFlareAccessLog{
			NodeID:     "node-dashboard-1",
			LoggedAt:   now.Add(-time.Minute),
			RemoteAddr: "10.0.0." + string(rune('1'+i%4)), // rough; fixed below
			Host:       "app.example.com",
			Path:       "/",
			UserAgent:  testUserAgent,
			StatusCode: 200,
			BytesSent:  100,
		})
	}
	ips := []string{"10.0.0.10", "10.0.0.11", "10.0.0.12", "10.0.0.13"}
	for i := 0; i < 11; i++ {
		logs[i].RemoteAddr = ips[i%4]
	}
	logs = append(logs, &model.OpenFlareAccessLog{
		NodeID:     "node-dashboard-1",
		LoggedAt:   now.Add(-time.Minute),
		RemoteAddr: ips[0],
		Host:       "app.example.com",
		Path:       "/err",
		UserAgent:  testUserAgent,
		StatusCode: 502,
		BytesSent:  10,
	})
	require.NoError(t, testhelper.SeedAccessLogs(ctx, logs))

	var sweep logstore.CapacitySweep
	_, err = sweep.Step(ctx)
	require.NoError(t, err)
	overview, err := GetOverview(ctx)
	require.NoError(t, err)
	require.NotNil(t, overview)

	assert.False(t, overview.GeneratedAt.(time.Time).IsZero())
	assert.Equal(t, 2, overview.Summary.TotalNodes)
	assert.Equal(t, 1, overview.Summary.OnlineNodes)
	assert.Equal(t, 1, overview.Summary.PendingNodes)
	assert.Equal(t, 0, overview.Summary.OfflineNodes)
	assert.Equal(t, 0, overview.Summary.UnhealthyNodes)

	assert.Equal(t, int64(12), overview.Traffic.RequestCount)
	assert.Equal(t, int64(4), overview.Traffic.UniqueVisitors)
	assert.Equal(t, int64(1), overview.Traffic.ErrorCount)
	assert.Equal(t, int64(1110), overview.Traffic.BytesProvided)
	assert.Equal(t, int64(0), overview.Traffic.BytesReceived)
	// QPS over 24h window
	assert.InDelta(t, 12.0/(24*3600.0), overview.Traffic.EstimatedQPS, 0.0001)
	assert.Equal(t, 1, overview.Traffic.ReportedNodes)
	// Node-level traffic from access log aggregates
	onlineNodeCheck := overview.Nodes
	require.NotEmpty(t, onlineNodeCheck)

	assert.InDelta(t, 55.0, overview.Capacity.AverageCPUUsagePercent, 1e-9)
	assert.InDelta(t, 50.0, overview.Capacity.AverageMemoryUsagePercent, 1e-9)
	assert.Equal(t, 0, overview.Capacity.HighCPUNodes)
	assert.Equal(t, 0, overview.Capacity.HighMemoryNodes)
	assert.Equal(t, 0, overview.Capacity.HighStorageNodes)

	require.NotNil(t, overview.Distributions.StatusCodes)
	require.NotNil(t, overview.Distributions.TopDomains)
	require.NotNil(t, overview.Distributions.SourceCountries)
	// Status/top domains/client breakdown come from access logs.
	assert.NotEmpty(t, overview.Distributions.StatusCodes)
	assert.NotEmpty(t, overview.Distributions.TopDomains)
	assert.Empty(t, overview.Distributions.SourceCountries)
	assert.Equal(t, [][]any{{"/", int64(11)}, {"/err", int64(1)}}, overview.Distributions.TopPaths)
	assert.Equal(t, [][]any{{"Chrome", int64(12)}}, overview.Distributions.TopBrowsers)
	assert.Equal(t, [][]any{{"macOS", int64(12)}}, overview.Distributions.TopOperatingSystems)
	assert.Equal(t, [][]any{{testUserAgent, int64(12)}}, overview.Distributions.TopUserAgents)

	require.Len(t, overview.Trends.Traffic24h, 24)
	require.Len(t, overview.Trends.Capacity24h, 24)
	require.Len(t, overview.Trends.Network24h, 24)
	require.Len(t, overview.Trends.DiskIO24h, 24)
	for _, row := range overview.Trends.Traffic24h {
		require.Len(t, row, 7)
	}
	for _, row := range overview.Trends.Capacity24h {
		require.Len(t, row, 4)
	}
	for _, row := range overview.Trends.Network24h {
		require.Len(t, row, 4)
	}
	for _, row := range overview.Trends.DiskIO24h {
		require.Len(t, row, 4)
	}

	require.Len(t, overview.Nodes, 2)
	for _, row := range overview.Nodes {
		require.Len(t, row, 17)
	}

	nodeByID := make(map[string][]any, len(overview.Nodes))
	for _, row := range overview.Nodes {
		nodeByID[row[1].(string)] = row
	}

	onlineNode := nodeByID["node-dashboard-1"]
	require.NotNil(t, onlineNode)
	assert.Equal(t, "Edge 1", onlineNode[2])
	assert.Equal(t, "online", onlineNode[6])
	assert.Equal(t, "healthy", onlineNode[7])
	// Latest-per-node health fields (indexes match compressDashboardNodes).
	assert.InDelta(t, 55.0, onlineNode[11], 1e-9) // cpu_usage_percent from latest snapshot
	assert.InDelta(t, 50.0, onlineNode[12], 1e-9) // memory_usage_percent
	assert.Equal(t, int64(12), onlineNode[14])    // request_count from access logs
	assert.Equal(t, int64(1), onlineNode[15])     // error_count
	assert.Equal(t, int64(4), onlineNode[16])     // unique visitors

	pendingNode := nodeByID["node-dashboard-2"]
	require.NotNil(t, pendingNode)
	assert.Equal(t, "Edge 2", pendingNode[2])
	assert.Equal(t, "pending", pendingNode[6])
	assert.Equal(t, "unknown", pendingNode[7])

	assert.InDelta(t, 55.0, overview.Capacity.AverageCPUUsagePercent, 1e-9)
	assert.Equal(t, 1, overview.Traffic.ReportedNodes)
}

func TestOverviewTrafficCountsUseSameWindow(t *testing.T) {
	cleanup := setupDashboardTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	now := time.Now().UTC()
	logs := []*model.OpenFlareAccessLog{
		{NodeID: "edge-a", LoggedAt: now.Add(-time.Minute), RemoteAddr: "192.0.2.1", StatusCode: 200, BytesSent: 100, RequestLength: 10},
		{NodeID: "edge-b", LoggedAt: now.Add(-time.Minute), RemoteAddr: "192.0.2.1", StatusCode: 399, BytesSent: 200, RequestLength: 20},
		// Include the oldest partial hour of the rolling 24-hour window.
		{NodeID: "edge-a", LoggedAt: now.Add(-24*time.Hour + time.Minute), RemoteAddr: "192.0.2.2", StatusCode: 400, BytesSent: 300, RequestLength: 30},
		{NodeID: "edge-b", LoggedAt: now.Add(-time.Minute), RemoteAddr: "192.0.2.2", StatusCode: 499, BytesSent: 400, RequestLength: 40},
		{NodeID: "edge-a", LoggedAt: now.Add(-time.Minute), RemoteAddr: "", StatusCode: 500, BytesSent: 500, RequestLength: 50},
		{NodeID: "edge-b", LoggedAt: now.Add(-time.Minute), RemoteAddr: "192.0.2.1", StatusCode: 599, BytesSent: 600, RequestLength: 60},
		{NodeID: "edge-a", LoggedAt: now.Add(-25 * time.Hour), RemoteAddr: "192.0.2.3", StatusCode: 404, BytesSent: 999, RequestLength: 99},
		{NodeID: "edge-a", LoggedAt: now.Add(time.Hour), RemoteAddr: "192.0.2.4", StatusCode: 403, BytesSent: 888, RequestLength: 88},
	}
	if err := testhelper.SeedAccessLogs(ctx, logs); err != nil {
		t.Fatalf("SeedAccessLogs() error = %v", err)
	}
	view, err := buildOverviewViewForHours(ctx, defaultDashboardHours)
	if err != nil {
		t.Fatalf("buildOverviewView() error = %v", err)
	}
	got := view.Traffic
	if got.RequestCount != 6 || got.UniqueVisitors != 2 || got.Status4xxCount != 2 || got.ErrorCount != 2 || got.BytesProvided != 2100 || got.BytesReceived != 210 {
		t.Errorf("buildOverviewView(mixed status/window logs).Traffic = %+v, want requests=6, unique IPs=2, 4xx=2, 5xx=2, provided=2100, received=210", got)
	}
}

func TestTrafficDistributionsRespectNodeScope(t *testing.T) {
	t.Cleanup(setupDashboardTestDB(t))
	ctx := t.Context()
	activeNode := &fixtures.OpenFlareNode{NodeID: uuid.NewString(), Name: "Active edge"}
	otherNode := &fixtures.OpenFlareNode{NodeID: uuid.NewString(), Name: "Other edge"}
	newNode := &fixtures.OpenFlareNode{NodeID: uuid.NewString(), Name: "New edge"}
	for _, node := range []*fixtures.OpenFlareNode{activeNode, otherNode, newNode} {
		require.NoError(t, db.DB(ctx).Create(node).Error)
	}
	loggedAt := time.Now().Add(-time.Minute)
	require.NoError(t, testhelper.SeedAccessLogs(ctx, []*model.OpenFlareAccessLog{
		{NodeID: activeNode.NodeID, LoggedAt: loggedAt, Host: "app.example.com", StatusCode: 200},
		{NodeID: otherNode.NodeID, LoggedAt: loggedAt, Host: "app.example.com", StatusCode: 200},
		{NodeID: otherNode.NodeID, LoggedAt: loggedAt, Host: "other.example.com", StatusCode: 404},
	}))

	activeView, err := observability.GetNodeObservability(ctx, activeNode.ID, observability.NodeQuery{})
	require.NoError(t, err)
	assert.Equal(t, []observability.DistributionItem{{Key: "200", Value: 1}}, activeView.Analytics.Distributions.StatusCodes)
	assert.Equal(t, []observability.DistributionItem{{Key: "app.example.com", Value: 1}}, activeView.Analytics.Distributions.TopDomains)

	newView, err := observability.GetNodeObservability(ctx, newNode.ID, observability.NodeQuery{})
	require.NoError(t, err)
	assert.Empty(t, newView.Analytics.Distributions.StatusCodes)
	assert.Empty(t, newView.Analytics.Distributions.TopDomains)

	overview, err := buildOverviewViewForHours(ctx, defaultDashboardHours)
	require.NoError(t, err)
	assert.Equal(t, []observability.DistributionItem{{Key: "200", Value: 2}, {Key: "404", Value: 1}}, overview.Distributions.StatusCodes)
	assert.Equal(t, []observability.DistributionItem{{Key: "app.example.com", Value: 2}, {Key: "other.example.com", Value: 1}}, overview.Distributions.TopDomains)
}

func TestOverviewCountryLatencies(t *testing.T) {
	t.Cleanup(setupDashboardTestDB(t))
	ctx := t.Context()
	now := time.Now().UTC()

	require.NoError(t, testhelper.SeedAccessLogs(ctx, []*model.OpenFlareAccessLog{
		{NodeID: "n1", LoggedAt: now.Add(-time.Minute), Region: "Japan", StatusCode: 200, RequestTimeMs: 40, TCPRTTUs: 12000},
		{NodeID: "n2", LoggedAt: now.Add(-time.Minute), Region: "Japan", StatusCode: 200, RequestTimeMs: 80, TCPRTTUs: 24000},
		{NodeID: "n1", LoggedAt: now.Add(-time.Minute), Region: "Germany", StatusCode: 200, RequestTimeMs: 220, TCPRTTUs: 0},
		// Historical records with neither request_time_ms nor tcp_rtt_us must be excluded from CountryLatencies.
		{NodeID: "n1", LoggedAt: now.Add(-time.Minute), Region: "Portugal", StatusCode: 200, RequestTimeMs: 0, TCPRTTUs: 0},
	}))

	view, err := buildOverviewViewForHours(ctx, defaultDashboardHours)
	require.NoError(t, err)
	require.Len(t, view.CountryLatencies, 2)
	assert.Equal(t, CountryLatency{
		Region:           "Japan",
		RequestCount:     2,
		AvgRequestTimeMs: 60,
		AvgTCPRTTMs:      18,
	}, view.CountryLatencies[0])
	assert.Equal(t, CountryLatency{
		Region:           "Germany",
		RequestCount:     1,
		AvgRequestTimeMs: 220,
		AvgTCPRTTMs:      0,
	}, view.CountryLatencies[1])

	payload, err := GetOverview(ctx)
	require.NoError(t, err)
	require.Len(t, payload.CountryLatencies, 2)
	assert.Equal(t, []any{"Japan", int64(2), float64(60), float64(18)}, payload.CountryLatencies[0])
	assert.Equal(t, []any{"Germany", int64(1), float64(220), float64(0)}, payload.CountryLatencies[1])
}

func TestDashboardOverviewStream(t *testing.T) {
	t.Cleanup(setupDashboardTestDB(t))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	at := time.Now().UTC().Add(-time.Minute)
	require.NoError(t, testhelper.SeedAccessLogs(ctx, []*model.OpenFlareAccessLog{
		{NodeID: "edge", LoggedAt: at, Host: "a.example", RemoteAddr: "192.0.2.1", StatusCode: 200, BytesSent: 20, RequestLength: 8},
		{NodeID: "edge", LoggedAt: at, Host: "b.example", RemoteAddr: "192.0.2.1", StatusCode: 200, BytesSent: 30, RequestLength: 12},
		{NodeID: "edge", LoggedAt: at, Host: "c.example", RemoteAddr: "192.0.2.2", StatusCode: 404},
	}))

	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/overview/events", StreamOverviewHandler)
	invalid := httptest.NewRecorder()
	router.ServeHTTP(invalid, httptest.NewRequest(http.MethodGet, "/overview/events?hours=1", nil))
	require.Equal(t, http.StatusBadRequest, invalid.Code)

	server := httptest.NewUnstartedServer(router)
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/overview/events?hosts=a.example&hosts=b.example", nil)
	require.NoError(t, err)
	res, err := server.Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	require.Equal(t, 2, res.ProtoMajor)
	require.Contains(t, res.Header.Get("Content-Type"), "text/event-stream")
	require.Equal(t, "no", res.Header.Get("X-Accel-Buffering"))

	scanner := bufio.NewScanner(res.Body)
	frames := map[string]string{}
	var event string
	var wireBytes int
	for scanner.Scan() {
		line := scanner.Text()
		wireBytes += len(line) + 1
		if line == "" && len(frames) == 2 {
			break
		}
		if value, ok := strings.CutPrefix(line, "event:"); ok {
			event = strings.TrimSpace(value)
		}
		if data, ok := strings.CutPrefix(line, "data:"); ok && event != "heartbeat" {
			require.Contains(t, []string{"overview", "pressure"}, event, "unexpected SSE event: %s", data)
			frames[event] = strings.TrimSpace(data)
		}
	}
	require.NoError(t, scanner.Err())
	require.Len(t, frames, 2)
	var overview streamOverview
	require.NoError(t, json.Unmarshal([]byte(frames["overview"]), &overview))
	assert.Equal(t, int64(3), overview.Traffic.RequestCount, "overview is unfiltered")
	assert.Equal(t, int64(50), overview.Traffic.BytesProvided)
	assert.Equal(t, int64(20), overview.Traffic.BytesReceived)
	var provided, received float64
	for _, row := range overview.Network24h {
		received += row[1].(float64)
		provided += row[2].(float64)
	}
	assert.Equal(t, float64(20), received)
	assert.Equal(t, float64(50), provided)

	var pressure streamPressure
	require.NoError(t, json.Unmarshal([]byte(frames["pressure"]), &pressure))
	bucket := (at.Unix() - pressure.BucketStart) / int64(pressure.BucketSeconds)
	require.Equal(t, 180, pressure.BucketSeconds)
	require.Len(t, pressure.Buckets, 24*60/3)
	require.Equal(t, [2]int64{2, 1}, pressure.Buckets[bucket])
	assert.Equal(t, [2]int64{0, 0}, pressure.Buckets[0])
	assert.Len(t, pressure.TopHosts, 2)
	assert.Equal(t, [][]any{{"192.0.2.1", float64(2)}}, pressure.TopIPs)

	previousOverview, err := GetOverview(ctx)
	require.NoError(t, err)
	previousPressure, err := observability.GetAccessLogOverview(ctx, observability.AccessLogOverviewQuery{
		Hours: 24, BucketMinutes: 3, Hosts: []string{"a.example", "b.example"},
	})
	require.NoError(t, err)
	oldOverviewBytes, err := json.Marshal(response.OK(previousOverview))
	require.NoError(t, err)
	oldPressureBytes, err := json.Marshal(response.OK(previousPressure))
	require.NoError(t, err)
	oldBytes := len(oldOverviewBytes) + len(oldPressureBytes)
	assert.Less(t, wireBytes, oldBytes/2)
	t.Logf("24h fixture, uncompressed response bodies: %d JSON bytes -> %d SSE bytes", oldBytes, wireBytes)
}

func readStreamFrames(t *testing.T, url string) (streamOverview, streamPressure) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)
	res, err := (&http.Client{}).Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)

	scanner := bufio.NewScanner(res.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	frames := map[string]string{}
	var event string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" && len(frames) == 2 {
			break
		}
		if value, ok := strings.CutPrefix(line, "event:"); ok {
			event = strings.TrimSpace(value)
		}
		if data, ok := strings.CutPrefix(line, "data:"); ok && event != "heartbeat" {
			require.Contains(t, []string{"overview", "pressure"}, event)
			frames[event] = strings.TrimSpace(data)
		}
	}
	require.NoError(t, scanner.Err())
	require.Len(t, frames, 2)

	var overview streamOverview
	require.NoError(t, json.Unmarshal([]byte(frames["overview"]), &overview))
	var pressure streamPressure
	require.NoError(t, json.Unmarshal([]byte(frames["pressure"]), &pressure))
	return overview, pressure
}

func TestDashboardWindowRangesAndAdaptiveBuckets(t *testing.T) {
	t.Cleanup(setupDashboardTestDB(t))
	ctx := t.Context()
	now := time.Now().UTC()

	require.NoError(t, testhelper.SeedAccessLogs(ctx, []*model.OpenFlareAccessLog{
		{NodeID: "edge-a", LoggedAt: now.Add(-1 * time.Hour), Host: "app.example", RemoteAddr: "192.0.2.1", StatusCode: 200, BytesSent: 100},
		{NodeID: "edge-a", LoggedAt: now.Add(-48 * time.Hour), Host: "app.example", RemoteAddr: "192.0.2.2", StatusCode: 200, BytesSent: 200},
		{NodeID: "edge-a", LoggedAt: now.Add(-120 * time.Hour), Host: "other.example", RemoteAddr: "192.0.2.3", StatusCode: 502, BytesSent: 300},
	}))

	overview24, err := GetOverviewForHours(ctx, 24)
	require.NoError(t, err)
	assert.Equal(t, int64(1), overview24.Traffic.RequestCount)
	assert.InDelta(t, 1.0/(24*3600.0), overview24.Traffic.EstimatedQPS, 1e-8)
	assert.Len(t, overview24.Trends.Traffic24h, 24)
	assert.Len(t, overview24.Trends.Capacity24h, 24)

	overview72, err := GetOverviewForHours(ctx, 72)
	require.NoError(t, err)
	assert.Equal(t, int64(2), overview72.Traffic.RequestCount)
	assert.InDelta(t, 2.0/(72*3600.0), overview72.Traffic.EstimatedQPS, 1e-8)
	assert.Len(t, overview72.Trends.Traffic24h, 72)
	assert.Len(t, overview72.Trends.Capacity24h, 72)

	overview168, err := GetOverviewForHours(ctx, 168)
	require.NoError(t, err)
	assert.Equal(t, int64(3), overview168.Traffic.RequestCount)
	assert.Equal(t, int64(1), overview168.Traffic.ErrorCount)
	assert.InDelta(t, 3.0/(168*3600.0), overview168.Traffic.EstimatedQPS, 1e-8)
	assert.Len(t, overview168.Trends.Traffic24h, 168)
	assert.Len(t, overview168.Trends.Capacity24h, 168)

	// Re-reading 24h must remain isolated from 72h and 168h cache entries.
	cached24, err := GetOverviewForHours(ctx, 24)
	require.NoError(t, err)
	assert.Equal(t, int64(1), cached24.Traffic.RequestCount)

	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/overview", GetOverviewHandler)
	router.GET("/overview/events", StreamOverviewHandler)

	badOverview := httptest.NewRecorder()
	router.ServeHTTP(badOverview, httptest.NewRequest(http.MethodGet, "/overview?hours=48", nil))
	require.Equal(t, http.StatusBadRequest, badOverview.Code)

	goodOverview := httptest.NewRecorder()
	router.ServeHTTP(goodOverview, httptest.NewRequest(http.MethodGet, "/overview?hours=168", nil))
	require.Equal(t, http.StatusOK, goodOverview.Code)

	server := httptest.NewServer(router)
	defer server.Close()

	stream72Overview, stream72Pressure := readStreamFrames(t, server.URL+"/overview/events?hours=72")
	assert.Equal(t, int64(2), stream72Overview.Traffic.RequestCount)
	assert.Len(t, stream72Overview.Traffic24h, 72)
	assert.Equal(t, 600, stream72Pressure.BucketSeconds)
	assert.Len(t, stream72Pressure.Buckets, 72*60/10)

	stream168Overview, stream168Pressure := readStreamFrames(t, server.URL+"/overview/events?hours=168&hosts=app.example")
	assert.Equal(t, int64(3), stream168Overview.Traffic.RequestCount)
	assert.Len(t, stream168Overview.Traffic24h, 168)
	assert.Equal(t, 900, stream168Pressure.BucketSeconds)
	assert.Len(t, stream168Pressure.Buckets, 168*60/15)
	assert.Equal(t, [][]any{{"app.example", float64(2)}}, stream168Pressure.TopHosts)
}
