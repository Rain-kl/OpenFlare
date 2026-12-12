// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package health

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/assert"
)

func TestReadyzAndMetrics(t *testing.T) {
	testdb.OpenMigratedSQLite(t)

	r := testhelper.NewTestGinEngine()
	r.Use(TrackHTTP())
	r.GET("/api/health", Health)
	r.GET("/readyz", Readyz)
	r.GET("/metrics", Metrics)

	wReady := httptest.NewRecorder()
	r.ServeHTTP(wReady, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	assert.Equal(t, http.StatusOK, wReady.Code)
	assert.Contains(t, wReady.Body.String(), `"ready"`)

	db.SetDB(nil)
	wNoDB := httptest.NewRecorder()
	r.ServeHTTP(wNoDB, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	assert.Equal(t, http.StatusServiceUnavailable, wNoDB.Code)
	assert.NotContains(t, wNoDB.Body.String(), "gorm")

	// Restore migrated DB for metrics check and simulate shutdown transition.
	testdb.OpenMigratedSQLite(t)
	RegisterBatchWriterStatsProvider(func() []analytics.BatchWriterStats {
		return []analytics.BatchWriterStats{
			{Name: "test_writer", Running: true, Depth: 3, Cap: 16, Drops: 1, MeasuresBacklog: true, BufferedBytes: 512, OldestMS: 37},
			{Name: "temporal_evidence", Running: false},
		}
	})
	wMetrics := httptest.NewRecorder()
	r.ServeHTTP(wMetrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	assert.Equal(t, http.StatusOK, wMetrics.Code)
	assert.Contains(t, wMetrics.Body.String(), "openflare_ready 1")
	assert.Contains(t, wMetrics.Body.String(), `openflare_batchwriter_running{writer="test_writer"} 1`)
	assert.Contains(t, wMetrics.Body.String(), `openflare_batchwriter_running{writer="temporal_evidence"} 0`)
	assert.Contains(t, wMetrics.Body.String(), `openflare_batchwriter_buffered_bytes{writer="test_writer"} 512`)
	assert.Contains(t, wMetrics.Body.String(), `openflare_batchwriter_oldest_milliseconds{writer="test_writer"} 37`)
	assert.Contains(t, wMetrics.Body.String(), `openflare_batchwriter_queue_depth{writer="test_writer"} 3`)
	assert.True(t, strings.HasPrefix(wMetrics.Header().Get("Content-Type"), "text/plain"))

	// Validate Redis disabled fail-closed check when Redis is flagged enabled but nil.
	prevRedisEnabled := config.Config.Redis.Enabled
	config.Config.Redis.Enabled = true
	t.Cleanup(func() { config.Config.Redis.Enabled = prevRedisEnabled })
	wNoRedis := httptest.NewRecorder()
	r.ServeHTTP(wNoRedis, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	assert.Equal(t, http.StatusServiceUnavailable, wNoRedis.Code)
	assert.Contains(t, wNoRedis.Body.String(), "redis unavailable")

	// Verify shutting down flips readiness to 503.
	if lifecycle.ShuttingDown() {
		t.Fatal("expected ShuttingDown() to be false before BeginShutdown")
	}
	lifecycle.BeginShutdown()
	t.Cleanup(func() {
		lifecycle.ResetForTest()
	})
	wShutting := httptest.NewRecorder()
	r.ServeHTTP(wShutting, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	assert.Equal(t, http.StatusServiceUnavailable, wShutting.Code)
	assert.Contains(t, wShutting.Body.String(), "shutting down")
}
